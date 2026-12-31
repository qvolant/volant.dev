package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"log"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	formLifetime = 2 * time.Hour
	sendWindow   = 10 * time.Minute
)

type digest = [sha256.Size]byte
type nonce = [16]byte

type contactHandler struct {
	sender Sender
	proxy  netip.Prefix
	now    func() time.Time
	secret [32]byte

	mu        sync.Mutex
	active    int
	global    quota
	visitors  map[digest]quota
	sends     map[digest]time.Time // Zero while sending, expiry after success.
	forms     map[nonce]formUse
	campaigns map[digest]*campaign
	counts    map[string]uint64
	reportAt  time.Time
}

type quota struct {
	count int
	until time.Time
}

type formUse struct {
	payload digest
	until   time.Time // Zero while sending.
}

type campaign struct {
	until time.Time
	uses  map[digest]int // Pending and delivered messages per normalized address.
}

func newContact(sender Sender, now func() time.Time) *contactHandler {
	proxy, err := netip.ParsePrefix(os.Getenv("TRUSTED_PROXY_CIDR"))
	if err != nil || proxy.Bits() == 0 {
		proxy = netip.Prefix{}
	}
	c := &contactHandler{
		sender: sender, proxy: proxy, now: now,
		visitors: make(map[digest]quota), sends: make(map[digest]time.Time),
		forms: make(map[nonce]formUse), campaigns: make(map[digest]*campaign),
		counts: make(map[string]uint64), reportAt: now().Add(sendWindow),
	}
	rand.Read(c.secret[:])
	return c
}

// Issuance is stateless. Only a form used for delivery needs a replay record.
type signedForm struct {
	id     nonce
	issued time.Time
}

const signedSize = 8 + len(nonce{})

func (c *contactHandler) issueToken() string {
	var data [signedSize + sha256.Size]byte
	binary.BigEndian.PutUint64(data[:8], uint64(c.now().UnixNano()))
	rand.Read(data[8:signedSize])
	mac := hmac.New(sha256.New, c.secret[:])
	mac.Write(data[:signedSize])
	return base64.RawURLEncoding.EncodeToString(mac.Sum(data[:signedSize]))
}

func (c *contactHandler) verifyToken(value string) (signedForm, bool) {
	enc := base64.RawURLEncoding.Strict()
	if len(value) != enc.EncodedLen(signedSize+sha256.Size) {
		return signedForm{}, false
	}
	data, err := enc.DecodeString(value)
	if err != nil || len(data) != signedSize+sha256.Size {
		return signedForm{}, false
	}
	mac := hmac.New(sha256.New, c.secret[:])
	mac.Write(data[:signedSize])
	if !hmac.Equal(data[signedSize:], mac.Sum(nil)) {
		return signedForm{}, false
	}
	issued := time.Unix(0, int64(binary.BigEndian.Uint64(data[:8])))
	age := c.now().Sub(issued)
	if age < 0 || age >= formLifetime {
		return signedForm{}, false
	}
	if age < 2*time.Second {
		c.note("fast")
	}
	return signedForm{id: nonce(data[8:signedSize]), issued: issued}, true
}

type contactAttempt struct {
	signedForm
	payload, body, email digest
	group                *campaign
}

func newAttempt(token signedForm, msg Message) contactAttempt {
	a := contactAttempt{signedForm: token}
	a.payload = sha256.Sum256([]byte(strings.Join([]string{msg.Name, msg.Email, msg.Service, msg.Message}, "\x00")))
	body := strings.ToLower(strings.Join(strings.Fields(msg.Message), " "))
	if utf8.RuneCountInString(body) >= 80 {
		a.body = sha256.Sum256([]byte(body))
		a.email = sha256.Sum256([]byte(strings.ToLower(msg.Email))) // Already trimmed by validation.
	}
	return a
}

func (c *contactHandler) prune(now time.Time) {
	for addr, q := range c.visitors {
		if !now.Before(q.until) {
			delete(c.visitors, addr)
		}
	}
	for id, until := range c.sends {
		if !until.IsZero() && !now.Before(until) {
			delete(c.sends, id)
		}
	}
	for id, use := range c.forms {
		if !use.until.IsZero() && !now.Before(use.until) {
			delete(c.forms, id)
		}
	}
	for body, group := range c.campaigns {
		if !now.Before(group.until) {
			delete(c.campaigns, body)
		}
	}
	if !now.Before(c.global.until) {
		c.global = quota{}
	}
}

// Reserve all limits together. Only successful reservations consume SMTP quota.
func (c *contactHandler) reserve(ip netip.Addr, a *contactAttempt) (int, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	c.prune(now)
	expiry := a.issued.Add(formLifetime)
	if !now.Before(expiry) || now.Before(a.issued) {
		return http.StatusUnprocessableEntity, "expired"
	}
	if use, ok := c.forms[a.id]; ok {
		if use.until.IsZero() {
			return http.StatusConflict, "pending"
		}
		if use.payload != a.payload {
			return http.StatusUnprocessableEntity, "reused"
		}
		return http.StatusSeeOther, "duplicate"
	}
	// Only actual SMTP attempts allocate replay records. A fresh duplicate cannot
	// exhaust storage by repeatedly confirming the same completed delivery.
	if until, ok := c.sends[a.payload]; ok {
		if until.IsZero() {
			return http.StatusConflict, "pending"
		}
		return http.StatusSeeOther, "duplicate"
	}
	visitor := sha256.Sum256(ip.AsSlice())
	q := c.visitors[visitor]
	switch {
	case q.count >= 5:
		return http.StatusTooManyRequests, "visitor"
	case c.active >= 8:
		return http.StatusTooManyRequests, "concurrent"
	case c.global.count >= 30:
		return http.StatusTooManyRequests, "global"
	case len(c.forms) >= 1024:
		return http.StatusTooManyRequests, "capacity"
	}
	until := now.Add(sendWindow)
	if a.body != (digest{}) {
		group := c.campaigns[a.body]
		if group == nil {
			group = &campaign{until: until, uses: make(map[digest]int)}
			c.campaigns[a.body] = group
		}
		if group.uses[a.email] == 0 && len(group.uses) >= 2 {
			return http.StatusTooManyRequests, "repeated_body"
		}
		group.uses[a.email]++
		a.group = group
	}
	if q.count == 0 {
		q.until = until
	}
	if c.global.count == 0 {
		c.global.until = until
	}
	q.count++
	c.visitors[visitor] = q
	c.global.count++
	c.active++
	c.sends[a.payload] = time.Time{}
	c.forms[a.id] = formUse{payload: a.payload}
	return http.StatusOK, "attempt"
}

func (c *contactHandler) finish(a contactAttempt, delivered bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.active--
	if delivered {
		c.sends[a.payload] = c.now().Add(sendWindow)
		c.forms[a.id] = formUse{a.payload, a.issued.Add(formLifetime)}
		return
	}
	delete(c.forms, a.id)
	delete(c.sends, a.payload)
	// A send may outlive its original window. Never decrement a newer campaign.
	if group := a.group; group != nil && c.campaigns[a.body] == group {
		group.uses[a.email]--
		if group.uses[a.email] == 0 {
			delete(group.uses, a.email)
		}
		if len(group.uses) == 0 {
			delete(c.campaigns, a.body)
		}
	}
}

// Fixed event names only. Report on traffic, without an idle timer or request data.
func (c *contactHandler) note(event string) {
	c.mu.Lock()
	now := c.now()
	var summary map[string]uint64
	if !now.Before(c.reportAt) {
		summary, c.counts = c.counts, make(map[string]uint64)
		c.reportAt = now.Add(sendWindow)
	}
	c.counts[event]++
	c.mu.Unlock()
	if len(summary) > 0 {
		log.Printf("contact counts %v", summary)
	}
}

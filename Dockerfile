FROM golang:1.26.12-alpine@sha256:4d2cf55d41880773be5cf6ad35fbdd53d3555d44e476a7892594482eac973bbe AS build
WORKDIR /src
COPY go.mod *.go favicon.ico ./
COPY templates/ templates/
COPY static/ static/
ENV CGO_ENABLED=0 GOTOOLCHAIN=local
RUN go test -count=1 ./... && go vet ./... && go build -trimpath -ldflags="-s -w" -o /volant .

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /volant /volant
ENV LISTEN_ADDR=0.0.0.0:8080
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/volant"]

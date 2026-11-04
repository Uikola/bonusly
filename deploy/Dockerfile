FROM golang:1.27.3-alpine AS builder

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -o /out/bonusly ./cmd/bonusly

FROM alpine:3.21

RUN apk add --no-cache ca-certificates tzdata \
    && adduser -D -u 10001 app
USER app

COPY --from=builder /out/bonusly /usr/local/bin/bonusly

EXPOSE 8080
ENTRYPOINT ["bonusly"]

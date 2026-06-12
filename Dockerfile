FROM golang:1.26-alpine AS builder

WORKDIR /build

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -o bin/iam-user-profile ./cmd/server

FROM gcr.io/distroless/static-debian12:nonroot

COPY --from=builder /build/bin/iam-user-profile /iam-user-profile

EXPOSE 8080

ENTRYPOINT ["/iam-user-profile"]

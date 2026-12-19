FROM golang:1.27.5@sha256:6db9523eb7ed8157357b9730693b4f860d7b087b22b3beda68c31f222a90f3c4 as build
WORKDIR /app/
COPY go.mod go.sum ./
COPY syntax/go.mod syntax/go.sum ./syntax/
RUN go mod download
COPY ./integration-tests/k8s/fixtures/otel-gen/ ./
RUN CGO_ENABLED=0 go build -o main main.go
FROM alpine:3.25@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e
COPY --from=build /app/main /app/main
CMD ["/app/main"]

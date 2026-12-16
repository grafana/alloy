FROM golang:1.27.5@sha256:69a66737734b5ce5a8fd0d5f4a6f2cfa052d4c5771d9617947b0603680551deb AS build

WORKDIR /src
COPY . .
RUN CGO_ENABLED=0 go build -o /otlp-profiles-sink ./integration-tests/docker/tests/otlp-profiles/sink

FROM scratch

COPY --from=build /otlp-profiles-sink /otlp-profiles-sink
ENTRYPOINT ["/otlp-profiles-sink"]

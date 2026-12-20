FROM golang:1.22-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
COPY cmd cmd
COPY internal internal
RUN go build -o /bin/gateway ./cmd/gateway && go build -o /bin/worker ./cmd/worker
FROM alpine:3.21
COPY --from=build /bin/gateway /bin/worker /usr/local/bin/
USER 65534:65534

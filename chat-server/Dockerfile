FROM golang:1.22-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY main.go ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /chat-server .

FROM alpine:3.20
RUN adduser -D -H -u 10001 chatserver
WORKDIR /app
COPY --from=build /chat-server /app/chat-server
RUN mkdir -p /app/data && chown -R chatserver:chatserver /app
USER chatserver
EXPOSE 8080
VOLUME ["/app/data"]
ENTRYPOINT ["/app/chat-server"]

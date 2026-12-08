FROM golang:1.27.1-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/ebilling .

FROM alpine:3.23
RUN apk add --no-cache ca-certificates \
    && addgroup -S ebilling \
    && adduser -S -G ebilling -h /app ebilling
WORKDIR /app
COPY --from=build /out/ebilling /usr/local/bin/ebilling
ENV SERVER_HOST=0.0.0.0 SERVER_PORT=8080
USER ebilling
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/ebilling"]

# ---- сборка ----
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -ldflags="-s -w" -o /out/psp ./cmd/server

# ---- рантайм ----
FROM alpine:3.21
RUN adduser -D -u 10001 psp
COPY --from=build /out/psp /usr/local/bin/psp
USER psp
EXPOSE 8080
ENTRYPOINT ["psp"]

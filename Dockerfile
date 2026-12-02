FROM golang:1.25-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -o /out/druid ./cmd/druid

FROM alpine:3.22
RUN apk add --no-cache ca-certificates && adduser -D druid
COPY --from=build /out/druid /usr/local/bin/druid
USER druid
ENTRYPOINT ["druid"]

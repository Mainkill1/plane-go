FROM golang:1.23-alpine AS build

WORKDIR /src
COPY go.mod ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/work-item-query ./cmd/work-item-query

FROM alpine:3.21

RUN adduser -D -H plane
USER plane

COPY --from=build /out/work-item-query /usr/local/bin/work-item-query

EXPOSE 8090
ENTRYPOINT ["work-item-query"]

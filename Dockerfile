FROM golang:1.26.3-alpine3.23 AS build
WORKDIR /src
LABEL barbie.stage=build
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
COPY web/ ./web/
COPY migrations/ ./migrations/
RUN CGO_ENABLED=0 go build -trimpath -o /out/barbie .

FROM alpine:3.23.4
COPY --from=build /out/barbie /usr/local/bin/barbie
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/barbie"]

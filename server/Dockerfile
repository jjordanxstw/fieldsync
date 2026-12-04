# syntax=docker/dockerfile:1

FROM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum* ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/fieldsync-server ./cmd/fieldsync-server

FROM gcr.io/distroless/static-debian13:nonroot
COPY --from=build /out/fieldsync-server /fieldsync-server
EXPOSE 8080
ENTRYPOINT ["/fieldsync-server"]

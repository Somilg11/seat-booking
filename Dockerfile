FROM golang:1.25-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o /server ./cmd

FROM alpine:3.22
WORKDIR /app
COPY --from=build /server ./server
COPY static ./static
USER nobody
EXPOSE 8080
CMD ["./server"]

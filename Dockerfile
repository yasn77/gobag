# syntax=docker/dockerfile:1

FROM --platform=$BUILDPLATFORM golang:1.27 AS builder
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .

ARG TARGETOS=linux
ARG TARGETARCH=amd64
ARG VERSION=dev
ARG COMMIT=none
ARG DATE=unknown

RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath \
  -ldflags "-s -w -X github.com/yasn77/gobag/internal/version.Version=${VERSION} -X github.com/yasn77/gobag/internal/version.Commit=${COMMIT} -X github.com/yasn77/gobag/internal/version.Date=${DATE}" \
  -o /out/gobag ./cmd/gobag

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=builder /out/gobag /gobag

ENV GOBAG_BAG=/bag
EXPOSE 8080

ENTRYPOINT ["/gobag"]
CMD ["serve", "--bag", "/bag", "--listen", ":8080"]

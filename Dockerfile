FROM --platform=$BUILDPLATFORM golang:1.26 AS build
ARG TARGETOS TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /mongo-rs-monitor .

FROM gcr.io/distroless/static:nonroot
COPY --from=build /mongo-rs-monitor /mongo-rs-monitor
ENTRYPOINT ["/mongo-rs-monitor"]

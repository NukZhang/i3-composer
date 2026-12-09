ARG PILOT_GO_IMAGE=golang:1.26.1-alpine
FROM --platform=$BUILDPLATFORM ${PILOT_GO_IMAGE} AS build
ARG TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
RUN CGO_ENABLED=0 GOOS=linux GOARCH="$TARGETARCH" go build -trimpath -ldflags="-s -w" -o /out/bridge . \
    && mkdir -p /out/state \
    && chmod 0700 /out/state

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /out/bridge /bridge
COPY --from=build --chown=65532:65532 /out/state /var/lib/feishu-pilot
USER 65532:65532
ENTRYPOINT ["/bridge"]

# livekit/sip at SIP_VERSION with the noise filter from this repository.
ARG GOVERSION=1.26

FROM golang:${GOVERSION} AS source
ARG SIP_VERSION
ARG ONNXRUNTIME_GO_VERSION=v1.38.1
RUN apt-get update && apt-get install -y --no-install-recommends pkg-config libopus-dev libopusfile-dev libsoxr-dev
WORKDIR /workspace
RUN test -n "$SIP_VERSION" && \
    git clone -q -c advice.detachedHead=false --depth 1 -b "$SIP_VERSION" https://github.com/livekit/sip.git . && \
    go mod download
COPY patches/ /patches/
RUN git apply --verbose /patches/*.patch && \
    go get github.com/yalue/onnxruntime_go@${ONNXRUNTIME_GO_VERSION}
COPY denoise/ pkg/denoise/

# ONNX Runtime and the model, pinned by checksum.
FROM debian:trixie-slim AS assets
ARG TARGETARCH
ARG ONNXRUNTIME_VERSION=1.32.0
ARG MODEL_REVISION=dd6818d00f50c836fed43a6243ebe49116de5964
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl
WORKDIR /assets
RUN set -eu; \
    case "$TARGETARCH" in \
      amd64) arch=x64;     sum=bb169b7e374731730d2ae406fb39de7be4b315f413a9132efe896261c31bb503 ;; \
      arm64) arch=aarch64; sum=81a46251dd90da4122f4b9ceb4433f836fbc79ee1eddffca7c09033af81a1939 ;; \
      *) echo "unsupported architecture: $TARGETARCH"; exit 1 ;; \
    esac; \
    curl -fsSL -o ort.tgz "https://github.com/microsoft/onnxruntime/releases/download/v${ONNXRUNTIME_VERSION}/onnxruntime-linux-${arch}-${ONNXRUNTIME_VERSION}.tgz"; \
    echo "$sum  ort.tgz" | sha256sum -c -; \
    tar xzf ort.tgz --strip-components=1; \
    cp -L "lib/libonnxruntime.so.${ONNXRUNTIME_VERSION}" libonnxruntime.so; \
    mkdir -p licenses; cp LICENSE licenses/onnxruntime.txt; cp ThirdPartyNotices.txt licenses/onnxruntime-third-party.txt; \
    curl -fsSL -o dpdfnet2_8khz.onnx "https://huggingface.co/Ceva-IP/DPDFNet/resolve/${MODEL_REVISION}/onnx/dpdfnet2_8khz.onnx"; \
    echo "6218f1dbd6e4bac5768c63b7d899fe7b84b3788f2a35c4e246d4ab0946165c5d  dpdfnet2_8khz.onnx" | sha256sum -c -

FROM source AS test
COPY --from=assets /assets/libonnxruntime.so /assets/dpdfnet2_8khz.onnx /assets/
ENV SIP_DENOISE_MODEL=/assets/dpdfnet2_8khz.onnx SIP_DENOISE_ONNXRUNTIME=/assets/libonnxruntime.so
RUN go vet ./pkg/denoise/ ./pkg/service/ && \
    go test -v -bench . -benchtime 300x ./pkg/denoise/

FROM source AS build
ARG SIP_VERSION
RUN CGO_ENABLED=1 go build -trimpath -ldflags "-s -w -X github.com/livekit/sip/version.Version=${SIP_VERSION#v}-denoise" -o /livekit-sip ./cmd/livekit-sip

FROM debian:trixie-slim
RUN apt-get update && \
    apt-get install -y --no-install-recommends libopus0 libopusfile0 libsoxr0 libstdc++6 ca-certificates && \
    rm -rf /var/lib/apt/lists/*
COPY --from=build /livekit-sip /bin/
COPY --from=assets /assets/libonnxruntime.so /usr/lib/livekit-sip/
COPY --from=assets /assets/dpdfnet2_8khz.onnx /usr/share/livekit-sip/
COPY --from=assets /assets/licenses/ /usr/share/doc/livekit-sip/
COPY LICENSE NOTICE patches/livekit-sip.patch /usr/share/doc/livekit-sip/
ENV SIP_DENOISE_ONNXRUNTIME=/usr/lib/livekit-sip/libonnxruntime.so
WORKDIR /sip
ENTRYPOINT ["livekit-sip", "--config=/sip/config.yaml"]

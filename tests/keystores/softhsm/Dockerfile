# SoftHSM with ML-DSA (PKCS#11 3.2) for the tests of the key store driver
# "pkcs11"; built from the source pinned in go.mod (tests/keystores/pkcs11.sh).
# renovate: datasource=docker depName=ubuntu
FROM ubuntu:26.04
RUN apt-get update && apt-get install -y --no-install-recommends \
      build-essential cmake pkg-config libssl-dev ca-certificates \
    && rm -rf /var/lib/apt/lists/*
COPY src /src
RUN cmake -S /src -B /build -DENABLE_MLDSA=ON -DENABLE_EDDSA=ON -DENABLE_P11_KIT=OFF -DBUILD_TESTS=OFF \
    && cmake --build /build -j"$(nproc)" && cmake --install /build && rm -rf /build /src
RUN groupadd -g 30100 ewiki-pkcs11 && useradd -u 30100 -g 30100 -M -s /usr/sbin/nologin ewiki-pkcs11
USER ewiki-pkcs11

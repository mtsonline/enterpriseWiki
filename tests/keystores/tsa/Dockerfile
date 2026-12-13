# A time-stamping authority after RFC 3161 (OpenSSL) for the tests of the
# key log anchor; its CA and certificate are made at the start
# (tests/keystores/tsa.sh).
# renovate: datasource=docker depName=ubuntu
FROM ubuntu:26.04
RUN apt-get update && apt-get install -y --no-install-recommends openssl python3 \
    && rm -rf /var/lib/apt/lists/* \
    && useradd -u 30200 -M -s /usr/sbin/nologin tsa && mkdir -p /tsa && chown tsa /tsa
COPY server.py /usr/local/bin/tsa-server
USER tsa
CMD ["python3", "/usr/local/bin/tsa-server"]

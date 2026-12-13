# OpenTimestamps calendar server (otsd) for the tests of the key log anchor
# (TestRealOTS). Only for the tests; nothing here is shipped.
#
# The otsd source is not part of this directory: tests/keystores/ots.sh
# fetches a pinned version through the Go module proxy, checks its hash
# and copies it to src/ before the build. The Python packages are pinned
# with their hashes in requirements.lock.
# syntax=docker/dockerfile:1
FROM python:3.11@sha256:9392c19067a0fc7e64ba20f7f35edf14a9002ede2a2b23e121bdba49e3252601

COPY requirements.lock /tmp/requirements.lock
# The two packages that come as source (leveldb, simplejson) build with the
# setuptools of the image; build isolation would fetch unpinned ones.
RUN --mount=type=secret,id=ca,required=false \
	if [ -s /run/secrets/ca ]; then export PIP_CERT=/run/secrets/ca; fi; \
	pip install --no-cache-dir --no-build-isolation --require-hashes -r /tmp/requirements.lock

COPY src /otsd
RUN useradd --create-home --uid 10001 ots && install -d -o ots -g ots /home/ots/.otsd /home/ots/.bitcoin
USER ots
WORKDIR /home/ots
ENTRYPOINT ["python3", "/otsd/otsd"]

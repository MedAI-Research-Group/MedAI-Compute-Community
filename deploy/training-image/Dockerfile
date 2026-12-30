# Supply the immutable digest of the full python:3.11-bookworm base (linux/amd64).
ARG PYTHON_BASE
FROM ${PYTHON_BASE}
COPY requirements.txt /opt/medai/requirements.txt
RUN for dep in sh bash tar gzip mktemp getconf; do command -v "$dep" || exit 1; done \
 && python3 -c "import sys; assert sys.version_info[:2] == (3, 11)" \
 && python3 -m pip install --no-cache-dir --only-binary=:all: --require-hashes -r /opt/medai/requirements.txt \
 && python3 -m pip check
ENV HOME=/data
WORKDIR /data
USER 21001:21001
CMD ["sleep", "infinity"]

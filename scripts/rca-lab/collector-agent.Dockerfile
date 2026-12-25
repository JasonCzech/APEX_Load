# The product's collector agent, built on the host for the lab's platform by
# rcalab.py agent, so that the image needs nothing pulled.
FROM scratch
COPY apexload-collector-agent /apexload-collector-agent
USER 65532:65532
ENTRYPOINT ["/apexload-collector-agent"]

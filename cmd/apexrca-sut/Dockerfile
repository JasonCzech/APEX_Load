# The binary is built on the host for the lab's platform (scripts/rca-lab), so
# that the image needs nothing pulled.
FROM scratch
COPY apexrca-sut /apexrca-sut
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/apexrca-sut"]

# NFSv3 server in user space, so the test does not need nfsd in the host kernel.
FROM debian:13-slim
RUN apt-get update \
    && apt-get install -y --no-install-recommends netbase nfs-ganesha nfs-ganesha-vfs rpcbind \
    && rm -rf /var/lib/apt/lists/* \
    && mkdir -p /nfsshare /run/ganesha /run/rpcbind
# overlayfs has no file handles, so the export needs a volume.
VOLUME /nfsshare
COPY ganesha.conf /etc/ganesha/ganesha.conf
CMD ["sh", "-c", "rpcbind && exec ganesha.nfsd -F -L STDOUT -f /etc/ganesha/ganesha.conf"]

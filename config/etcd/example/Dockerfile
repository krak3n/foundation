# A single etcd node for trying the example, for development only: it has no
# authentication and no TLS, so whoever can reach its port can read and change every
# key. "make etcd-up" publishes the port on 127.0.0.1 only; never publish it wider,
# and never use this for anything but development.
#
# The image is pinned by digest, so what runs is what was reviewed (the tag
# v3.7.4 is the version of the client library the module uses). To move it, look the
# digest of the new tag up in the registry and change it here.
FROM quay.io/coreos/etcd:v3.7.4@sha256:641c8cb2492aedf4c693b20029a56f325f9b18754bb7dc9f6eac22c99786228c

# It listens on every address inside the container, which is what lets a published
# port reach it, and advertises the loopback address a client on this machine uses.
# Extra flags given to "docker run" come after these, such as the compaction ones.
ENTRYPOINT ["/usr/local/bin/etcd", \
  "--name=example", \
  "--data-dir=/var/lib/etcd", \
  "--listen-client-urls=http://0.0.0.0:2379", \
  "--advertise-client-urls=http://127.0.0.1:2379"]

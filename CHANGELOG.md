# Changelog

All notable changes to atualiza. Versions follow [SemVer](https://semver.org/); images are
published as `registry.gutocarvalho.net/images/atualiza:<version>-<build>`.

## 0.1.1 — 2026-11-08

- SSH asks only for the host key types recorded in known_hosts: a server that offers ECDSA first no longer fails as a "key mismatch" against its recorded ed25519 key.

## 0.1.0 — 2026-11-08

- First version: one round lists what runs (Kubernetes manifests from a GitLab repository, and containers on hosts through a read-only SSH probe), compares each image with the newest stable release upstream (Docker Hub, GitHub, Gitea/Forgejo, GitLab) and sends a direct message on Mastodon with the versions that are new since the last message; nothing new, no message. Meant to run every hour, with upstream tags cached for 6 hours. Once a day (or once a week), a report with everything behind, the versions announced since the previous report marked new.
- Adding or removing what is watched is one line of text: containers and Kubernetes apps are found on their own; a rules file says where an image's releases live, marks our own builds of someone else's app, images that only publish `latest`, and images to `ignore`; a watch file covers software that isn't a container we can see (current version written down or read from a JSON endpoint).
- `report.json` in the data directory with the whole round, for the table page that comes next.

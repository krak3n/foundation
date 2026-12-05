# Tools are pinned to a version rather than @latest, so that what runs here and in
# the release workflow can't change under us. Go checks a tagged version against the
# checksum database, so it can't be replaced after the fact.
ACTIONLINT_VERSION ?= v1.7.12
STATICCHECK_VERSION ?= v0.8.2

# --- Development ---

# Modules other than the root that have code and tests of their own. They require
# the root module at its last release, and are tested against the code in this
# checkout, so they are built in a workspace, which is not committed. "make
# workspace" makes it, with nothing to install, and is what CI uses.
MODULES ?= config/yaml config/etcd

.PHONY: workspace
workspace:
	go work init . $(addprefix ./,$(MODULES))

# The modules we release, and no other go.mod that happens to be on disk (a local stub
# needs a core that is not released). GOWORK=off so that a local go.work, which is not
# committed, cannot change the answer.
.PHONY: tidy
tidy:
	@set -e; for dir in . $(MODULES); do \
		echo "go mod tidy: $${dir}"; \
		(cd "$${dir}" && GOWORK=off go mod tidy); \
	done

# Fails, and changes nothing, when a go.mod or go.sum is not what tidy would write.
.PHONY: tidy-check
tidy-check:
	@set -e; for dir in . $(MODULES); do \
		echo "go mod tidy -diff: $${dir}"; \
		(cd "$${dir}" && GOWORK=off go mod tidy -diff); \
	done

.PHONY: vet
vet:
	go vet ./...
	@set -e; for dir in $(MODULES); do echo "go vet: $${dir}"; (cd "$${dir}" && go vet ./...); done

# staticcheck is run from its pinned version without being added to go.mod. An
# older one can't read what a newer toolchain builds, so raise it with Go.
.PHONY: staticcheck
staticcheck:
	go run honnef.co/go/tools/cmd/staticcheck@$(STATICCHECK_VERSION) ./...
	@set -e; for dir in $(MODULES); do echo "staticcheck: $${dir}"; (cd "$${dir}" && go run honnef.co/go/tools/cmd/staticcheck@$(STATICCHECK_VERSION) ./...); done

.PHONY: test
test:
	go test -race -count=1 -timeout 60s ./...
	@set -e; for dir in $(MODULES); do echo "go test: $${dir}"; (cd "$${dir}" && go test -race -count=1 -timeout 120s ./...); done

# --- A real etcd to try config/etcd/example against, for development only ---
#
# One node in a container with no login and no TLS, so the port is published on
# 127.0.0.1 and nowhere else. COMPACTION=1 turns on aggressive compaction, to try a
# watch that falls behind. The image is pinned by digest in the Dockerfile, which is
# sent on standard input so that nothing else is copied into the build. Other containers
# on this machine's Docker network can reach it too, and so may a web page in a local
# browser through etcd's HTTP gateway: put nothing in it that matters. KEY, VALUE and
# KEYS are taken as typed (make expands nothing in them) and go into single quotes, so
# they must not contain one. ETCD_NAME is the container and the image tag, so lower case.
ETCD_NAME ?= foundation-etcd-example
# What etcd-get lists. Not ETCD_PREFIX, which the example reads from the environment.
KEYS ?= /config/
# make would expand a $ in these as it exports them.
unexport KEY VALUE KEYS

.PHONY: etcd-up
etcd-up:
	docker build -q -t $(ETCD_NAME) - < config/etcd/example/Dockerfile
	-docker rm -f $(ETCD_NAME) > /dev/null 2>&1
	docker run -d --name $(ETCD_NAME) -p 127.0.0.1:2379:2379 $(ETCD_NAME) $(if $(COMPACTION),--auto-compaction-mode=revision --auto-compaction-retention=5)
	@i=0; until docker exec $(ETCD_NAME) etcdctl endpoint health > /dev/null 2>&1; do \
		i=$$((i+1)); [ $$i -lt 30 ] || { echo 'etcd did not become ready'; exit 1; }; sleep 1; \
	done; echo 'etcd is ready on 127.0.0.1:2379'

.PHONY: etcd-down
etcd-down:
	docker rm -f $(ETCD_NAME)

# make etcd-put KEY=/config/shop/api/region VALUE=eu-west
.PHONY: etcd-put
etcd-put:
	@test -n '$(value KEY)' || { echo 'usage: make etcd-put KEY=/config/shop/api/region VALUE=eu-west'; exit 2; }
	docker exec $(ETCD_NAME) etcdctl put -- '$(value KEY)' '$(value VALUE)'

.PHONY: etcd-get
etcd-get:
	docker exec $(ETCD_NAME) etcdctl get --prefix -- '$(value KEYS)'

# The release tooling: the scripts that write a release tag into versions.yaml and move
# the provider modules to it, the checkers that keep the workflows and the release files from
# regressing, and the version check (see .github/scripts).
.PHONY: test-scripts
test-scripts:
	bash .github/scripts/test-set-core-version.sh
	bash .github/scripts/test-cascade.sh
	python3 -m unittest discover -s .github/scripts

# Every commit of this branch since it left main must be a conventional commit (CI runs
# the same check on a pull request). MAIN is where the branch is compared from.
MAIN ?= origin/main

.PHONY: check-commits
check-commits:
	python3 .github/scripts/check_commits.py --base "$$(git merge-base $(MAIN) HEAD)" --head "$$(git rev-parse HEAD)"

.PHONY: lint-workflows
lint-workflows:
	python3 .github/scripts/check_workflows.py
	go run github.com/rhysd/actionlint/cmd/actionlint@$(ACTIONLINT_VERSION) .github/workflows/*.yml
	@# zizmor is installed separately (brew install zizmor); CI runs it too, online.
	@if command -v zizmor >/dev/null 2>&1; then zizmor --offline --no-progress .github; else echo "zizmor is not installed: skipped (CI runs it)"; fi

# Every go.mod asks for the oldest Go the project supports: the first release of the
# one before the current stable (go 1.26.0 while 1.27 is stable; CI checks it, see
# .github/scripts/check_go_versions.py). When a release ships, the check goes red and
# this is the fix: make go-version GO=1.27
.PHONY: go-version
go-version:
	@case "$(GO)" in 1.[1-9]|1.[1-9][0-9]|1.[1-9][0-9][0-9]) ;; *) echo "GO is required, as a release such as 1.26" >&2; exit 1;; esac
	@set -e; for dir in $$(find . -name go.mod -not -path '*/testdata/*' -exec dirname {} \;); do \
		echo "go $(GO).0: $${dir}"; \
		(cd "$${dir}" && go mod edit -go=$(GO).0); \
	done

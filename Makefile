.PHONY: build install test validate-api generate-api generate-operator-api generate-publish-api generate-md-docs check-client oapi-codegen

VERSION ?= dev
OAPI_CODEGEN ?= $(shell go env GOPATH)/bin/oapi-codegen

build: generate-api check-client
	CGO_ENABLED=0 go build -ldflags "-X github.com/highcard-dev/druid-cli/internal.Version=$(VERSION)" -o ./bin/druid ./cmd/druid

install: build
	install -m 0755 ./bin/druid /usr/local/bin/druid

test: check-client
	go test ./...

check-client:
	@deps="$$(go list -deps ./cmd/druid)" && if printf '%s\n' "$$deps" | grep -E '^(k8s[.]io/|sigs[.]k8s[.]io/|github[.]com/(docker|moby)/)'; then \
		echo "The Druid CLI must not link deployment runtime packages" >&2; exit 1; \
	fi

oapi-codegen:
	@test -x "$(OAPI_CODEGEN)" || GOBIN="$(abspath $(dir $(OAPI_CODEGEN)))" go install github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@v2.5.1

generate-api: generate-operator-api generate-publish-api generate-backup-api

generate-backup-api: oapi-codegen
	"$(OAPI_CODEGEN)" -config api/backup-oapi-codegen.yaml api/backup.openapi.yaml

generate-operator-api: oapi-codegen
	"$(OAPI_CODEGEN)" -config api/operator-oapi-codegen.yaml api/operator.openapi.yaml

generate-publish-api: oapi-codegen
	"$(OAPI_CODEGEN)" -config api/publish-oapi-codegen.yaml api/publish.openapi.json

validate-api: generate-api
	git diff --exit-code -- internal/operatorapi/generated.go internal/publishapi/generated.go internal/backupapi/generated.go

generate-md-docs:
	go run ./docs_md

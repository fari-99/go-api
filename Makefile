SWAG ?= $(shell go env GOPATH)/bin/swag
SWAG_VERSION ?= v1.16.4
SPEC_DIR := docs/swagger

.PHONY: swagger swagger-install

# Generate API specs into docs/swagger:
#   swagger.json / swagger.yaml  -> Swagger 2.0 (swag)
#   openapi.json / openapi.yaml  -> OpenAPI 3.0 (converted by tools/openapi3)
# docs.go is skipped on purpose: it imports swaggo/swag, which is not vendored.
# Runs automatically in the dev container before each build (go-global build.sh).
swagger:
	$(SWAG) init -g cmd/servers/main/main.go -o $(SPEC_DIR) --outputTypes json,yaml --exclude vendor,tools,storages
	go run -C tools/openapi3 . $(CURDIR)/$(SPEC_DIR)/swagger.json $(CURDIR)/$(SPEC_DIR)

swagger-install:
	go install github.com/swaggo/swag/cmd/swag@$(SWAG_VERSION)

URMAILCTL ?= ../../urmail/bin/urmailctl
ESBUILD ?= $(shell if [ -x ../../urmail/web/node_modules/.bin/esbuild ]; then echo ../../urmail/web/node_modules/.bin/esbuild; else echo npx --yes esbuild; fi)
SIGNING_KEY ?= $(HOME)/.urmail/official-signing.key
STAGE_DIR := dist/stage

.PHONY: build build-frontend test pack clean

build-frontend:
	mkdir -p dist
	@if [ ! -d ../../urmail/web/node_modules/esbuild ] && [ ! -d frontend/node_modules/esbuild ] && [ ! -d node_modules/esbuild ]; then \
		npm install --no-save --no-package-lock --prefix frontend esbuild; \
	fi
	node frontend/build-esm.mjs

build: build-frontend
	GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared -o plugin.wasm .

test:
	go test -v ./...

pack: build
	@rm -rf $(STAGE_DIR)
	@mkdir -p $(STAGE_DIR)/dist dist
	cp plugin.wasm $(STAGE_DIR)/plugin.wasm
	cp manifest.json $(STAGE_DIR)/manifest.json
	cp dist/index.mjs $(STAGE_DIR)/dist/index.mjs
	cp -R i18n $(STAGE_DIR)/i18n
	$(URMAILCTL) plugin pack --dir $(STAGE_DIR) --out dist/urmail-ai.urplug --key $(SIGNING_KEY)
	@rm -rf $(STAGE_DIR)

clean:
	rm -rf dist plugin.wasm

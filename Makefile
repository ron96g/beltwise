PYTHON ?= python3
NPM ?= npm

.PHONY: quickstart quickstart-down docs docs-serve docs-check

quickstart: ## Install BELTWISE and the generic example into a local kind cluster.
	./install.sh

quickstart-down: ## Remove the local quickstart kind cluster.
	./uninstall.sh

docs: ## Generate the agent guides and build the public documentation site.
	$(PYTHON) tools/docs/gen.py
	$(NPM) --prefix site ci --no-audit --no-fund
	$(NPM) --prefix site run build

docs-serve: ## Run the public documentation site locally.
	$(NPM) --prefix site start

docs-check: ## Check generated guides and build the public documentation site.
	$(PYTHON) tools/docs/gen.py --check
	$(NPM) --prefix site ci --no-audit --no-fund
	$(NPM) --prefix site run build

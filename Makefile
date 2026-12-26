SHELL := /usr/bin/env bash
GO ?= go
APP_IMAGE ?= user-api:1.0.0

.PHONY: help deploy db-init build-image deploy-nacos deploy-monitoring deploy-api urls test test-go smoke traffic check-resources shutdown clean

help: ## Show available targets
	@grep -E '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  %-18s %s\n", $$1, $$2}'

deploy: ## Deploy the whole stack to minikube (db, image, nacos, monitoring, api)
	./scripts/deploy.sh all

db-init: ## Create userdb database, schema and seed data in Docker Postgres
	./scripts/deploy.sh db

build-image: ## Build the Go API image and load it into minikube
	./scripts/deploy.sh image

deploy-nacos: ## Install/upgrade Nacos via Helm
	./scripts/deploy.sh nacos

deploy-monitoring: ## Install/upgrade kube-prometheus-stack via Helm
	./scripts/deploy.sh monitoring

deploy-api: ## Install/upgrade user-api via Helm
	./scripts/deploy.sh api

urls: ## Print access URLs
	./scripts/deploy.sh urls

test-go: ## Run Go unit tests
	cd app && $(GO) test ./...

smoke: ## Run the end-to-end smoke test
	./scripts/smoke-test.sh

traffic: ## Generate demo traffic for Grafana (DURATION=60)
	./scripts/traffic.sh $(DURATION)

check-resources: ## Check whether the minikube nodes have enough CPU/memory/disk
	./scripts/check-resources.sh

test: test-go smoke ## Run unit tests and smoke test

shutdown: ## Stop all app services/namespaces but keep minikube and Docker Postgres running
	./scripts/shutdown.sh

clean: ## Uninstall Helm releases and delete their namespaces (keeps the Docker database)
	-helm uninstall user-api -n user-api
	-helm uninstall monitoring -n monitoring
	-helm uninstall nacos -n nacos
	-kubectl delete namespace user-api monitoring nacos --ignore-not-found --wait=false

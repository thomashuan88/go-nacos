# syntax=docker/dockerfile:1
# Jenkins controller image with the toolchain required by the go-nacos pipeline:
# Go (tests), Docker CLI + buildx (image build/load), kubectl, Helm and minikube.
FROM jenkins/jenkins:lts

USER root

ARG GO_VERSION=1.26.0
ARG KUBECTL_VERSION=v1.37.0
ARG HELM_VERSION=v4.1.1
ARG MINIKUBE_VERSION=v1.39.0
ARG DOCKER_VERSION=29.0.1
ARG BUILDX_VERSION=v0.39.1

RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates curl git make python3 procps \
    && rm -rf /var/lib/apt/lists/*

# Go toolchain for `go vet` / `go test`.
RUN curl -fsSL "https://go.dev/dl/go${GO_VERSION}.linux-amd64.tar.gz" -o /tmp/go.tgz \
    && tar -C /usr/local -xzf /tmp/go.tgz \
    && rm /tmp/go.tgz \
    && ln -sf /usr/local/go/bin/go /usr/local/bin/go \
    && ln -sf /usr/local/go/bin/gofmt /usr/local/bin/gofmt

# Docker CLI (talks to the host daemon through the mounted /var/run/docker.sock).
RUN curl -fsSL "https://download.docker.com/linux/static/stable/x86_64/docker-${DOCKER_VERSION}.tgz" -o /tmp/docker.tgz \
    && tar -C /tmp -xzf /tmp/docker.tgz \
    && install -m 0755 /tmp/docker/docker /usr/local/bin/docker \
    && mkdir -p /usr/libexec/docker/cli-plugins \
    && curl -fsSL "https://github.com/docker/buildx/releases/download/${BUILDX_VERSION}/buildx-${BUILDX_VERSION}.linux-amd64" \
         -o /usr/libexec/docker/cli-plugins/docker-buildx \
    && chmod 0755 /usr/libexec/docker/cli-plugins/docker-buildx \
    && rm -rf /tmp/docker /tmp/docker.tgz

# kubectl
RUN curl -fsSL "https://dl.k8s.io/release/${KUBECTL_VERSION}/bin/linux/amd64/kubectl" \
      -o /usr/local/bin/kubectl \
    && chmod 0755 /usr/local/bin/kubectl

# Helm
RUN curl -fsSL "https://get.helm.sh/helm-${HELM_VERSION}-linux-amd64.tar.gz" -o /tmp/helm.tgz \
    && tar -C /tmp -xzf /tmp/helm.tgz \
    && install -m 0755 /tmp/linux-amd64/helm /usr/local/bin/helm \
    && rm -rf /tmp/helm.tgz /tmp/linux-amd64

# minikube (used by `minikube image load` to push locally built images into the nodes)
RUN curl -fsSL "https://storage.googleapis.com/minikube/releases/${MINIKUBE_VERSION}/minikube-linux-amd64" \
      -o /usr/local/bin/minikube \
    && chmod 0755 /usr/local/bin/minikube

USER jenkins
ENV PATH="/usr/local/go/bin:${PATH}"

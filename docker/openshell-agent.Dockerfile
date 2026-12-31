# Base OpenShell agent sandbox image for `dotdev`.
#
# Published as a multi-arch base image on GHCR by the release workflow and also
# buildable locally via `just openshell-build-image`. Only baseline OSS tooling
# and /etc/dotdev/AGENT_CONTEXT.md are baked into the image; third-party agent
# CLIs (opencode, agy, copilot) are installed automatically by `dotdev` after sandbox
# creation so they are never redistributed inside container layers.
#
# Override the base image or target platform if needed:
#
#   just openshell-build-image --platform linux/arm64 --build-arg BASE_IMAGE=ubuntu:26.04

ARG BASE_IMAGE=ubuntu:26.04
FROM ${BASE_IMAGE}

ENV DEBIAN_FRONTEND=noninteractive
ENV PATH="/home/agent/.opencode/bin:/home/agent/.local/bin:/usr/local/bin:${PATH}"

# Install baseline runtime tooling (explicitly omitting sudo).
# NOTE: Whenever you add or remove tools here, keep docker/AGENT_CONTEXT.md in sync.
RUN apt-get update \
    && apt-get install -y --no-install-recommends \
        bash \
        ca-certificates \
        curl \
        gh \
        git \
        jq \
        openssh-client \
        ripgrep \
    && rm -rf /var/lib/apt/lists/*

# Create unprivileged runtime user `agent` (UID 1000 / GID 1000).
# Ubuntu base images may pre-allocate UID/GID 1000 to `ubuntu`; reclaim it if present
# so `agent` consistently gets 1000:1000 across base image overrides.
RUN if id -u 1000 >/dev/null 2>&1; then \
        existing_user="$(getent passwd 1000 | cut -d: -f1)"; \
        if [ "${existing_user}" != "agent" ]; then \
            userdel -r "${existing_user}" >/dev/null 2>&1 || userdel "${existing_user}"; \
        fi; \
    fi \
    && if getent group 1000 >/dev/null 2>&1; then \
        existing_group="$(getent group 1000 | cut -d: -f1)"; \
        if [ "${existing_group}" != "agent" ]; then \
            groupdel "${existing_group}"; \
        fi; \
    fi \
    && if ! getent group agent >/dev/null 2>&1; then \
        groupadd -g 1000 agent; \
    fi \
    && if ! id -u agent >/dev/null 2>&1; then \
        useradd -m -d /home/agent -s /bin/bash -u 1000 -g 1000 agent; \
    fi \
    && mkdir -p \
        /workspace \
        /workspace/projects \
        /workspace/config \
        /home/agent/.cache \
        /home/agent/.local/bin \
        /home/agent/.opencode/bin \
        /home/agent/.config/opencode \
        /home/agent/.gemini \
        /home/agent/.copilot \
    && chown -R agent:agent /workspace /home/agent

# Bake canonical sandbox context into /etc/dotdev (read-only at runtime via Landlock)
# and symlink it into each agent CLI's global instructions path.
# NOTE: Keep docker/AGENT_CONTEXT.md in sync with any tools added/removed in this Dockerfile.
COPY docker/AGENT_CONTEXT.md /etc/dotdev/AGENT_CONTEXT.md
RUN chmod 0755 /etc/dotdev \
    && chmod 0644 /etc/dotdev/AGENT_CONTEXT.md \
    && mkdir -p /workspace/.config/opencode /workspace/.gemini /workspace/.copilot \
    && ln -sf /etc/dotdev/AGENT_CONTEXT.md /home/agent/.config/opencode/AGENTS.md \
    && ln -sf /etc/dotdev/AGENT_CONTEXT.md /home/agent/.gemini/AGENTS.md \
    && ln -sf /etc/dotdev/AGENT_CONTEXT.md /home/agent/.copilot/AGENTS.md \
    && ln -sf /etc/dotdev/AGENT_CONTEXT.md /workspace/.config/opencode/AGENTS.md \
    && ln -sf /etc/dotdev/AGENT_CONTEXT.md /workspace/.gemini/AGENTS.md \
    && ln -sf /etc/dotdev/AGENT_CONTEXT.md /workspace/.copilot/AGENTS.md \
    && chown -R agent:agent /workspace/.config /workspace/.gemini /workspace/.copilot \
    && chown -h agent:agent \
        /home/agent/.config/opencode/AGENTS.md \
        /home/agent/.gemini/AGENTS.md \
        /home/agent/.copilot/AGENTS.md \
        /workspace/.config/opencode/AGENTS.md \
        /workspace/.gemini/AGENTS.md \
        /workspace/.copilot/AGENTS.md

# Drop privileges for runtime execution inside OpenShell.
# Agent CLIs (opencode, agy, copilot) are provisioned automatically by `dotdev` after
# sandbox creation rather than baked into this image.
USER agent
WORKDIR /workspace

CMD ["sleep", "infinity"]

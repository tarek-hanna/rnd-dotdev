# Local OpenShell agent sandbox image for `dotdev openshell`.
#
# Built locally via `just openshell-build-image` so proprietary/third-party agent CLIs
# are never redistributed and no secrets are baked into layers.
#
# Optional agent CLI installation (disabled by default so the image builds cleanly
# offline). Pass INSTALL_*=1 together with the exact local install command to install
# each CLI into /usr/local/bin during the root build stage, for example:
#
#   just openshell-build-image \
#     --build-arg INSTALL_COPILOT=1 \
#     --build-arg COPILOT_INSTALL_CMD='curl -fsSL <copilot-install-url> | sh' \
#     --build-arg INSTALL_OPENCODE=1 \
#     --build-arg OPENCODE_INSTALL_CMD='curl -fsSL <opencode-install-url> | bash' \
#     --build-arg INSTALL_AGY=1 \
#     --build-arg AGY_INSTALL_CMD='curl -fsSL <agy-install-url> | sh'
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
        /home/agent/.cache \
        /home/agent/.local/bin \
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

# Optional agent CLI build args. OpenCode and Antigravity CLI (agy) are enabled
# by default and installed into the unprivileged `agent` user's home directory
# so they work cleanly under OpenShell with no `sudo` at runtime.
ARG INSTALL_COPILOT=0
ARG COPILOT_INSTALL_CMD=""
ARG INSTALL_OPENCODE=1
ARG OPENCODE_INSTALL_CMD="curl -fsSL https://opencode.ai/v2/install | bash"
ARG INSTALL_AGY=1
ARG AGY_INSTALL_CMD="curl -fsSL https://antigravity.google/cli/install.sh | bash"

RUN set -eu; \
    if [ "${INSTALL_COPILOT}" = "1" ]; then \
        if [ -z "${COPILOT_INSTALL_CMD}" ]; then \
            echo "ERROR: INSTALL_COPILOT=1 requires COPILOT_INSTALL_CMD to be set." >&2; \
            exit 1; \
        fi; \
        echo "Installing GitHub Copilot CLI into /usr/local/bin..." >&2; \
        bash -euo pipefail -c "${COPILOT_INSTALL_CMD}"; \
    fi

# Drop privileges for runtime execution inside OpenShell.
USER agent
WORKDIR /workspace

RUN set -eu; \
    if [ "${INSTALL_OPENCODE}" = "1" ]; then \
        if [ -z "${OPENCODE_INSTALL_CMD}" ]; then \
            echo "ERROR: INSTALL_OPENCODE=1 requires OPENCODE_INSTALL_CMD to be set." >&2; \
            exit 1; \
        fi; \
        echo "Installing OpenCode CLI..." >&2; \
        bash -euo pipefail -c "${OPENCODE_INSTALL_CMD}"; \
    fi; \
    if [ "${INSTALL_AGY}" = "1" ]; then \
        if [ -z "${AGY_INSTALL_CMD}" ]; then \
            echo "ERROR: INSTALL_AGY=1 requires AGY_INSTALL_CMD to be set." >&2; \
            exit 1; \
        fi; \
        echo "Installing Antigravity CLI (agy)..." >&2; \
        bash -euo pipefail -c "${AGY_INSTALL_CMD}"; \
    fi

CMD ["sleep", "infinity"]

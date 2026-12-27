# `dotdev` Complementary Specification (v2.0 — Isolation & Reproducibility Alternatives)

> **Purpose:** Complementary exploration to [SPEC.md](./SPEC.md) (Phase 1). No implementation changes are proposed here yet—this document evaluates alternatives to **Docker Sandboxes (`sbx`)** that deliver both **reproducibility** and **isolation** on Apple Silicon macOS, and outlines how `dotdev` could adopt one or more of them in v2.0.

---

## 1. Evaluation Criteria

Every option is scored against the priorities established in Phase 1:

1. **Isolation Boundary:** Shared kernel namespace (weak) vs dedicated microVM/VM kernel (strong) vs kernel policy + supervisor fence vs remote cloud hardware (strongest).
2. **Reproducibility:** Declarative config that rebuilds an identical workshop (`apt`, OCI images, pinned packages, VM templates, YAML security policies).
3. **macOS Resource Footprint:** RAM/CPU/disk overhead on an Apple Silicon laptop when running 1 or multiple environments.
4. **Agent Ergonomics & Secrets:** Can an autonomous agent run `sudo`, install tools, or run Docker without exposing host files or `/workspace/.env` tokens?
5. **`dotdev` Integration Cost:** Go SDK vs shelling out to a CLI, image reuse, and how cleanly it fits `dotdev`'s existing commands.

---

## 2. Technology Comparison Matrix

| Option | Isolation Boundary | Reproducibility | Idle / Multi-Env Cost (Mac) | Docker-in-Workshop | Secrets / Egress Control | `dotdev` Fit |
|---|---|---|---|---|---|---|
| **Docker Containers (`dotdev` v1 baseline)** | Shared Linux kernel (inside Docker Desktop VM) | High (generated `ubuntu:26.04` Dockerfile + `.dotdev.yml`) | Very low | Unsafe (needs host socket) | Weak (`.env` readable in `/workspace`; manual proxy) | Built & working |
| **Docker Sandboxes (`sbx`)** | Dedicated microVM per sandbox (`Virtualization.framework`) | Medium–High (preset + template) | Low–Medium (1 shared VM ideal; N VMs heavy) | **Built-in private daemon** | **Strong** (host-side proxy presets + credential boundary) | CLI wrapper (`sbx`) |
| **NVIDIA OpenShell (`NVIDIA/OpenShell`)** | Kernel-level defense-in-depth (**Landlock**, **`seccomp`**, unprivileged) + network fence *(via Linux VM on macOS)* | High (declarative YAML policies + gateway control plane) | Medium (gateway + supervisor + runtime) | No (blocks `sudo` / privilege escalation by design) | **Strongest** (opaque credential placeholders swapped by trusted supervisor for approved endpoints) | CLI/API wrapper (`openshell-cli` / gateway) |
| **Apple `container` (`v1.0+`, macOS 26+)** | **Dedicated microVM per container** (`Virtualization.framework`) | **High** (standard OCI images; same Dockerfile as v1!) | **Very low** (zero idle overhead; sub-second boot) | Not built-in (needs nested VM/remote) | Manual (standard networking; no built-in LLM proxy) | CLI wrapper (`container`) |
| **Lima / Colima** | Single shared Linux VM (`vz`), containers inside share VM kernel | **High** (declarative YAML template + cloud-init) | Low (1 VM shared across repos) | Safe inside VM boundary | Manual (firewall/proxy inside VM or host) | CLI wrapper (`limactl` / `colima`) |
| **OrbStack** | Shared VM for containers, or isolated Linux **machines** | Medium–High (OCI + cloud-init) | **Lowest** commercial Docker VM UX | Inside Linux machine | Manual | Docker SDK or `orb` CLI |
| **Podman (`podman machine`)** | Rootless containers inside a Linux VM | High (OCI / Containerfile) | Low (1 VM) | Rootless Podman | Manual | Podman/Docker-compat API |
| **Nix / Devbox / Flox** *(layer, not sandbox)* | **None** (runs directly on host unless wrapped in a VM) | **Highest** (bit-for-bit pinned lockfiles) | Negligible | N/A | N/A | Pair *inside* any VM/container |
| **Cloud MicroVMs (E2B, Fly Machines, Modal, Daytona)** | Remote Firecracker / VM hardware | High (snapshot + OCI image) | **Zero local** (network latency + cost) | Varies (often supported) | **Strong** (keys stay off laptop; ephemeral) | REST/Go SDK |

---

## 3. Deep Dive on the Top Options

### 3.1 Apple `container` (`apple/container`, v1.0.0 — June 2026)
- **What it is:** Apple's open-source (Apache 2.0) native container tool built directly on `Virtualization.framework` for Apple Silicon (macOS 26+). Every container runs inside its own lightweight microVM with a minimal Swift init (`vminitd`).
- **Why it stands out for `dotdev`:**
  - **Zero idle tax:** unlike Docker Desktop or Lima, no always-on VM sits eating RAM when containers are stopped.
  - **Drops right into v1's mental model:** `dotdev`'s existing per-directory workflow (`init` / `start` / `shell` / `exec` / `rebuild` / `delete`) and standard OCI images (`ubuntu:26.04` + `curl` + `packages:`) map almost 1:1—except every single container gets **hardware-level microVM isolation** instead of sharing a kernel.
- **Limitations:**
  - macOS 26+ on Apple Silicon only (no Linux/Windows parity).
  - No built-in host-side LLM/credential proxy or private Docker daemon inside each microVM like `sbx`.
  - No Go SDK (would shell out to the `container` CLI).

### 3.2 Lima / Colima (Single Shared VM Model)
- **What it is:** Open-source Linux VM manager on macOS using Apple's `Virtualization.framework` (`vz`) with declarative YAML provisioning.
- **Why it stands out:**
  - Directly matches the **"1 shared VM for all agentic work"** model—clone repos and use git worktrees inside one reproducible VM (`lima.yaml` defines packages, mounts, networks, and limits).
  - Great for keeping host RAM usage predictable and fixed (e.g., cap the VM at 4–8 GB RAM, 4 CPUs).
  - Very mature, transparent, and easy to wipe/recreate cleanly (`limactl delete` + `limactl start`).
- **Limitations:**
  - All repos/agents inside that single VM share the same VM kernel and filesystem (unless separated into sub-containers).
  - No built-in host-side credential-injecting HTTP proxy like `sbx` or OpenShell.

### 3.3 Docker Sandboxes (`sbx`)
- **What it is:** Docker's purpose-built microVM runtime for autonomous agents (dedicated kernel, private Docker daemon per VM, host-side network/credential proxy presets).
- **Why it stands out:**
  - Turnkey local option combining a **private Docker daemon** inside the microVM with a **host-side network & credential proxy**—solving both Docker-in-VM and `/workspace/.env` leakage without custom plumbing.
- **Limitations:**
  - Vendor-driven ecosystem moving quickly; requires `sbx` CLI.
  - Best used as **1 shared VM** (not N per-project VMs) due to RAM/disk overhead.

### 3.4 NVIDIA OpenShell (`NVIDIA/OpenShell`)
- **What it is:** An open-source, policy-driven runtime and sandboxing architecture built specifically for fleets of autonomous AI agents. Split into four layers: `openshell-cli` (operator CLI), `openshell-server` (gateway control plane), `openshell-supervisor` (trusted-side proxy/policy engine), and `openshell-sandbox` (in-boundary runtime).
- **Why it stands out:**
  - **Strongest credential boundary:** directly solves the raw token problem (`OPENROUTER_API_TOKEN`, Copilot, etc.). Agents only see **opaque credential placeholders** inside the sandbox; the trusted `openshell-supervisor` dynamically swaps in real keys *only* on policy-approved outbound endpoints, blocking prompt-injection exfiltration.
  - **Defense-in-depth declarative YAML policies:** combines Linux **Landlock** (strict read/write filesystem allowlists), **`seccomp`** + unprivileged execution (blocks `sudo` and dangerous syscalls), and a **default-deny network fence** routing all DNS/TCP through the supervisor.
  - **Open-source & multi-agent ready:** designed to govern fleets of autonomous agents cleanly, not just single laptop sessions.
- **Limitations (trade-offs vs `dotdev` v1):**
  - **Heavier architecture:** running a gateway + supervisor + sandbox runtime is more control plane than a single lightweight laptop dev wrapper needs.
  - **Linux-first kernel primitives:** Landlock and `seccomp` require a Linux kernel, so on macOS OpenShell runs inside a Linux VM/container runtime rather than replacing your macOS hypervisor directly.
  - **Stricter workshop feel:** blocking `sudo`/privilege escalation is great for untrusted autonomous agents, but intentionally restricts the "install anything freely" dev-machine freedom of `dotdev` Phase 1.

### 3.5 Nix / Devbox / Flox (Complementary Reproducibility Layer)
- **What it is:** Declarative, lockfile-pinned package & shell environments.
- **Key insight:** Nix/Devbox does **not** isolate processes—it solves **reproducibility** far better than `apt-get install` (no drifting Ubuntu package versions).
- **Best use:** Pair `devbox.json` or `flake.nix` **inside** a microVM (`apple/container`, `Lima`, `sbx`, or OpenShell) so both halves are rock-solid:
  - **MicroVM / OpenShell** = isolation & policy boundary.
  - **Nix/Devbox** = bit-for-bit reproducible toolchain inside `/workspace`.

### 3.6 Cloud MicroVMs (Firecracker: E2B, Fly Machines, Modal, Daytona)
- **What it is:** Ephemeral remote VMs off your laptop entirely.
- **Why it stands out:**
  - Zero fan noise, zero local RAM/disk hit, strongest separation from your macOS host, instant snapshot/rollback for agent experiments.
- **Limitations:**
  - Recurring cost, requires internet, higher edit/feedback latency than local mounts, and you have to move code + secrets over the network.

---

## 4. Three Viable Architectures for `dotdev` v2.0

### Path A — `apple/container` as Native Per-Directory MicroVM Backend *(Recommended for everyday dev)*
- Keep `dotdev`'s exact Phase 1 UX (`init`, `start`, `shell`, `exec`, `rebuild`, `delete`, `list,ls`).
- Add `backend: apple-container` alongside `backend: docker`.
- **Win:** True per-project microVM isolation with zero idle VM overhead and standard OCI images.

### Path B — Global Single Shared VM (`sbx`, `Lima`, or `OpenShell`) for Agents *(Recommended for autonomous agents)*
- Keep `dotdev` v1 containers for fast disposable per-directory workshops.
- Add a separate global command group (e.g., `dotdev vm up|shell|exec|reset|status`) backed by:
  - **`sbx`** if you want turnkey private Docker-in-VM + host proxy,
  - **`OpenShell`** if you want open-source policy-driven defense-in-depth + opaque credential placeholder swapping, or
  - **`Lima`** if you want a minimal, transparent Linux VM with capped resources.

### Path C — Local Isolation + Declarative Reproducibility + Credential Proxy
- Combine **Path A or B** with:
  1. Optional `devbox.json` / `flake.nix` support inside the workshop (replacing ad-hoc `apt` drift).
  2. Either **OpenShell's supervisor pattern** (opaque placeholders swapped on the trusted side) or a minimal host-side credential proxy so API tokens like `OPENROUTER_API_TOKEN` never enter `/workspace/.env` or container env at all.

---

## 5. High-Level `dotdev` v2.0 Design Delta (No Implementation Yet)

If we proceed with v2.0, the smallest clean refactor is:
1. **`internal/backend` interface** decoupling `internal/cli` from `*docker.Client` (`Ping`, `Start`, `Stop`, `Restart`, `Rebuild`, `Exec`, `Shell`, `Delete`, `Inspect`).
2. **`.dotdev.yml` additions** (backwards-compatible; defaults to `backend: docker`):
   ```yaml
   backend: docker # docker | apple-container | sandbox | openshell | lima
   ```
3. **`~/.config/dotdev/state.json` v2** adding `backend` (and optional `scope: project | global`), auto-migrating v1 entries as `backend: "docker"`.
4. **`dotdev list,ls`** gains a `BACKEND` column so all environments remain visible in one table.

---

## 6. Open Questions to Narrow v2.0

1. **Primary goal for v2.0:** Replace the shared-kernel Docker Engine per-project model with **Apple `container`**, or add a **single shared agent runtime** (`sbx` / `OpenShell` / `Lima`) alongside v1?
2. **Strictness vs freedom:** Do you want an open dev workshop (`sudo`, `apt install`, Docker-in-VM) or OpenShell-style strictness (no `sudo`, Landlock/seccomp, default-deny egress)?
3. **OS portability:** Do you care about Linux/Windows support later, or is macOS 26+ Apple Silicon–only fine?
4. **Reproducibility strictness:** Is `ubuntu:26.04` + `apt` `packages:` good enough, or do you want pinned lockfiles via `Devbox` / `Nix` inside the workshop?
5. **Secrets boundary:** Adopt **OpenShell's opaque placeholder + supervisor swap**, rely on `sbx`'s host proxy, or keep `dotdev` standalone with a minimal host-side proxy?

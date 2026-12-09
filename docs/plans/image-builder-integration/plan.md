# Image builder integration delivery plan

## Goal

Enable disconnected Capp image registry tracking and source builds across the operator, backend, CLI, MCP, frontend, and release artifacts.

**References:** [research](research.md), [requirements](requirements.md)

## Plan phases

1. **Container App Operator image updater:** establish Capp image-update capability.
2. **Backend image updater integration:** integrate image updating into the backend.
3. **CLI and MCP image updater integration:** integrate image updating into the CLI and MCP.
4. **Frontend image updater integration:** integrate image updating into the frontend.
5. **Image Builder Operator rebuild tags:** publish ordinary builds to a configured output tag and release or requested builds to trigger-selected tags in the same repository.
6. **Backend ImageBuild integration:** integrate ImageBuild management into the backend.
7. **CLI and MCP ImageBuild integration:** integrate ImageBuild management into the CLI and MCP.
8. **Frontend ImageBuild integration:** integrate ImageBuild management into the frontend.
9. **Disconnected build release artifacts:** deliver the required disconnected build artifacts.

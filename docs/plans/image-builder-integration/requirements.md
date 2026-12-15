# Image builder integration requirements

## Goal

Enable RCS platform users to deploy Capp images built from source or tracked from a registry in a disconnected environment.

**Sources:** [research](research.md)

## Functional requirements

- FR01: An RCS platform user must be able to configure a Capp to build its image from application source.

- FR02: The system must support Buildfile builds for application source.

- FR10: The system must support builds without a Buildfile for Python, Go, JavaScript, C#, and Java applications.

- FR03: The system must prevent duplicate concurrent builds from publishing to the same output image.

- FR04: The system must make the output of a successful build available for Capp deployment.

- FR05: An RCS platform user must be able to configure registry tracking for an image.

- FR06: Authorized RCS platform users must be able to view build, registry-tracking, and tracked-Capp deployment status.

- FR07: The system must preserve a Capp's build and registry-tracking configuration through backup, rollback, and migration.

- FR08: Each Capp configured for registry tracking must deploy the selected newly available image version according to its configured rollout behavior.

- FR09: A successfully built image must be deployable to Capps in other supported clusters without repeating the build.

- FR11: Changes to ImageBuild configuration must not trigger a build; builds must start only from an explicit request.

- FR12: `capp-backend` must accept supported Git provider push-event webhooks and route each request directly to the ImageBuild named by its URL without resource discovery.

## Non-functional requirements

- NFR01: Builds must complete without Internet access, using available internal build inputs and dependencies.

- NFR02: The feature must use user-supplied credentials; it must not provision credentials.

- NFR03: The feature must rely on platform-provided build infrastructure and trust configuration; it must not provision or validate that infrastructure.

- NFR04: The feature release must include the disconnected build dependencies needed for the supported build capabilities as a compatible pinned set.

## Out of scope

- Making user application source or Dockerfiles compatible with available internal sources.
- Detailed API contracts, UI/CLI/MCP surface selection, implementation plans, and test design.

## Assumptions

- The platform prerequisites described in the research are available where builds run.
- The manually validated build flow remains representative of the supported disconnected platform path; Capp integration itself is unverified.

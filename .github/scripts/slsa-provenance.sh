#!/usr/bin/env bash
# Prints a SLSA v1 provenance predicate for the current GitHub Actions run,
# for `cosign attest --type slsaprovenance1`. The builder id is the workflow
# identity that also signs the attestation.
#
# Inputs: the default GitHub Actions variables, plus SOURCE_REF (the git ref
# that was built, e.g. refs/tags/v1.2.3) and SOURCE_COMMIT (its commit SHA).
set -euo pipefail

: "${GITHUB_SERVER_URL:?}" "${GITHUB_REPOSITORY:?}" "${GITHUB_REPOSITORY_ID:?}"
: "${GITHUB_REPOSITORY_OWNER_ID:?}" "${GITHUB_WORKFLOW_REF:?}" "${GITHUB_EVENT_NAME:?}"
: "${GITHUB_RUN_ID:?}" "${GITHUB_RUN_ATTEMPT:?}" "${RUNNER_ENVIRONMENT:?}"
: "${SOURCE_REF:?}" "${SOURCE_COMMIT:?}"

repository_url="${GITHUB_SERVER_URL}/${GITHUB_REPOSITORY}"
# GITHUB_WORKFLOW_REF is <owner>/<repo>/<path>@<ref>.
workflow="${GITHUB_WORKFLOW_REF#"${GITHUB_REPOSITORY}/"}"

jq --null-input \
  --arg repository "${repository_url}" \
  --arg workflow_path "${workflow%@*}" \
  --arg workflow_ref "${workflow#*@}" \
  --arg builder_id "${GITHUB_SERVER_URL}/${GITHUB_WORKFLOW_REF}" \
  --arg event_name "${GITHUB_EVENT_NAME}" \
  --arg repository_id "${GITHUB_REPOSITORY_ID}" \
  --arg repository_owner_id "${GITHUB_REPOSITORY_OWNER_ID}" \
  --arg runner_environment "${RUNNER_ENVIRONMENT}" \
  --arg source_ref "${SOURCE_REF}" \
  --arg source_commit "${SOURCE_COMMIT}" \
  --arg invocation_id "${repository_url}/actions/runs/${GITHUB_RUN_ID}/attempts/${GITHUB_RUN_ATTEMPT}" \
  '{
    buildDefinition: {
      buildType: "https://actions.github.io/buildtypes/workflow/v1",
      externalParameters: {
        workflow: {ref: $workflow_ref, repository: $repository, path: $workflow_path}
      },
      internalParameters: {
        github: {
          event_name: $event_name,
          repository_id: $repository_id,
          repository_owner_id: $repository_owner_id,
          runner_environment: $runner_environment
        }
      },
      resolvedDependencies: [
        {uri: "git+\($repository)@\($source_ref)", digest: {gitCommit: $source_commit}}
      ]
    },
    runDetails: {
      builder: {id: $builder_id},
      metadata: {invocationId: $invocation_id}
    }
  }'

## Commits

Every commit needs a DCO sign-off: commit with `git commit -s`. The DCO check blocks pull requests with unsigned commits, merge commits included. Pass this on to subagents that commit. See `CONTRIBUTING.md`.

## Agent skills

### Issue tracker

Issues are tracked in deep worx's internal Linear (team DWX, label `auspex`); GitHub Issues is the public intake, triaged into Linear. Each effort (map → spec → tickets → implement) lives in its own project with `Planning` and `Delivery` milestones. See `docs/agents/issue-tracker.md`.

### Triage labels

Default triage label vocabulary (needs-triage, needs-info, ready-for-agent, ready-for-human, wontfix). See `docs/agents/triage-labels.md`.

### Domain docs

Single-context: one `CONTEXT.md` and `docs/adr/` at the repo root. See `docs/agents/domain.md`.

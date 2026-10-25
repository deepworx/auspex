# Issue tracker: Linear

Issues and specs for this repo live in Linear: team **deep worx** (`DWX`), scoped by the `auspex` label in the `Repo` label group. Use the Linear MCP tools (`mcp__plugin_linear_linear__*`).

Linear is internal to deep worx. The public intake is GitHub Issues: `/triage` reads them with `gh issue list` / `gh issue view <number> --comments` and files a linked Linear issue for each accepted one.

## Conventions

- **Create an issue**: `save_issue` with `team: "DWX"`, `labels: ["auspex", ...]`, `title`, and a Markdown `description`.
- **Read an issue**: `get_issue` with the identifier (e.g. `DWX-42`), plus `list_comments` for the discussion.
- **List issues**: `list_issues` with `team: "DWX"`, `label: "auspex"`, and appropriate `state` filters. Filter further by triage label client-side.
- **Comment on an issue**: `save_comment` on the issue.
- **Apply / remove labels**: `save_issue` with `id` and `addLabels` / `removeLabels`. Never use `labels`: it replaces the full set and would drop `auspex`.
- **Close**: `save_comment` with the reason, then `save_issue` with `state: "Done"` (`"Canceled"` for wontfix, `duplicateOf` for duplicates).

Workflow states: Backlog → Todo → In Progress → In Review → Done (also Canceled, Duplicate).

PR titles reference the issue identifier, e.g. `feat(<scope>): add retry logic (DWX-42)`.

## Effort lifecycle: one project per effort

Every effort runs map → spec → tickets → implement inside **one Linear project** in team DWX. Every issue of the effort (map, decision tickets, spec, implementation tickets) gets `project: "<project>"` and one of the project's two milestones, in addition to the `auspex` label.

| Milestone  | Holds                                                         | Reached when                              |
| ---------- | ------------------------------------------------------------- | ----------------------------------------- |
| `Planning` | the wayfinder map, its decision tickets, and the spec         | the spec is published as `ready-for-agent` |
| `Delivery` | the implementation tickets from `/to-tickets`, worked by `/implement` | every implementation ticket is Done |

- **Start an effort**: when `/wayfinder` charts a new map (or `/to-spec` runs with no existing effort), create the project first: `save_project` with `name` (the destination, short), `addTeams: ["DWX"]`, `labels: ["auspex"]`, and a `summary`. Then create both milestones with `save_milestone` (`project`, `name: "Planning"` / `"Delivery"`). Reuse an existing project when the work belongs to an ongoing effort; check `list_projects` with `team: "DWX"`, `label: "auspex"`.
- **Map, decision tickets, spec**: `save_issue` with `project` and `milestone: "Planning"`. The spec references the map it came out of.
- **Implementation tickets**: `save_issue` with `project` and `milestone: "Delivery"`. If they come from a spec, set `parentId` to the spec issue.
- **Implement**: when `/implement` picks up a ticket, it works within the ticket's project; any follow-up issue it files goes into the same project and `Delivery`.
- **Finish**: once every `Delivery` ticket is Done, set the project to `state: "Completed"` with `save_project`.

## Pull requests as a triage surface

**PRs as a request surface: yes.** _(Set to `yes` if this repo treats external GitHub PRs as feature requests; `/triage` reads this flag.)_

When set to `yes`, triage external PRs with `gh pr list` / `gh pr view <number> --comments` / `gh pr diff <number>`, keeping only `authorAssociation` of `CONTRIBUTOR`, `FIRST_TIME_CONTRIBUTOR`, or `NONE`, and file a linked Linear issue for any accepted request.

## When a skill says "publish to the issue tracker"

Create a Linear issue in team DWX with the `auspex` label, inside the effort's project and milestone (see "Effort lifecycle" above). Standalone bugs or chores outside any effort may skip the project.

## When a skill says "fetch the relevant ticket"

Run `get_issue` with the identifier, plus `list_comments`.

## Wayfinding operations

Used by `/wayfinder`. The **map** is a single issue with **child** issues as tickets.

- **Map**: an issue labelled `auspex` + `wayfinder:map` in the effort's project, milestone `Planning`, holding the Notes / Decisions-so-far / Fog body. Create the project and milestones first if the effort is new.
- **Child ticket**: a sub-issue of the map (`save_issue` with `parentId: <map>`), same project, milestone `Planning`, labelled `auspex` + `wayfinder:<type>` (`research`/`prototype`/`grilling`/`task`). Once claimed, the ticket is assigned to the driving dev.
- **Blocking**: Linear's native blocking relations (`save_issue` with `blockedBy` / `blocks`). A ticket is unblocked when every blocker is in a completed or canceled state.
- **Frontier query**: `list_issues` with `parentId: <map>`, keep open ones (not Done/Canceled/Duplicate), drop any with an open blocker or an assignee; first in map order wins.
- **Claim**: `save_issue` with `assignee: "me"` and `state: "In Progress"`, the session's first write.
- **Resolve**: `save_comment` with the answer, then `save_issue` with `state: "Done"`, then append a context pointer (gist + link) to the map's Decisions-so-far.

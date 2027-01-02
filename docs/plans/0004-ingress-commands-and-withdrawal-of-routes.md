# 0004. Ingress commands and the withdrawal of routes

## Goal

The rest of the shared ingress in the Core tier, and the routes of stateful services. When the work is complete:

- `ingress logs`, `ingress status` and `ingress setup` exist (ING-045, ING-040, ING-041);
- the settings of an ingress can be changed after its creation, and every command that uses an ingress names the settings that differ (ING-011);
- `remove` withdraws the routes of what it removes, and no longer refuses a project with routes (OPR-030);
- a stateful service may have routes (ING-027);
- `ingress upgrade` and `ingress remove` exist (ING-042, ING-046), which belong to Release 1 and follow the Core tier here.

Not part of this plan: maintenance mode, supplied certificates and with them `ingress setup --certificates`, access control of routes, global options and snippets.

## Steps

Each step is one pull request and changes the specification where it has to state more.

- [x] 1. **`ingress logs`.** The log of the ingress container of each selected server, read through the engine, with the options and the line form of ING-045. It shares the reading and the forms of time with `logs`. A server without an ingress container ends the command with exit class 4. Tested against the model server and once against the real ingress.
- [x] 2. **`ingress status`.** The items and states of ING-040, as text and as a document, from the observation that the preflight phase of a deployment already makes. It takes no lock and settles no interrupted change. The cases that wait for it follow in the same pull request: TLS-005-3 and those that the texts of milestone M6 name. `--internal-ca` is refused until the internal certificate authority exists (TLS-012).
- [ ] 3. **`ingress setup`: creation and repair.** The plan for each server, the server-wide lock and the audit log; the creation by ING-012, outside a deployment; the repair of an ingress that is `not running` or `activation interrupted`. A difference in a setting is shown, and the command refuses to apply it until step 4. The fault-injection scenarios run the command through every boundary.
- [ ] 4. **`ingress setup`: changed settings.** A difference that takes effect by reload is one activation with new settings. One that takes effect by replacement replaces the container and returns to the previous settings when the new container fails its check (ING-043). The confirmation, the comparison of the plan under the lock, and the refusal of a plan that changed. The findings `ing.settings_differ` and `ing.image_differs` of ING-011 in the preflight phase of `deploy` and `rollback`.
- [ ] 5. **Withdrawal of routes in `remove`.** The command withdraws the routes of each service in its scope by an activation before it stops the container, deletes the pointer files, and detaches the ingress from the network of the project and environment before it removes the network. The order and the marker are those of [ingress.md](../design/ingress.md). The fault-injection scenarios of `remove` run with a routed project.
- [ ] 6. **Routes of a stateful service that is created.** They are added after its readiness check (ING-027), and a later deployment leaves them unchanged. `remove --stateful` withdraws them.

Steps 1 and 2 change nothing on a server. Steps 3 to 6 change how the ingress is changed, and each needs `make integration-ingress` and the full interruption run.

## Open points

- **Tier of the replacement.** ING-041 belongs to the Core tier and changes settings by the replacement of ING-043, which belongs to Release 1. Step 4 builds the part of ING-043 that `ingress setup` uses. Its tier is not changed.
- **Changed routes of an existing stateful service.** They take effect only by `service update` or `deploy --update-stateful` (ING-027), which belong to the updates of stateful services. After step 6 a deployment names the difference and leaves the routes as they are, as it does for every other difference of such a service (DAT-009).
- **Hook points of `ingress setup`.** HKS-004 states those that run with this command. Whether the runner of the hook entries can be used without a release is established in step 3; until it is used, a configuration with entries at these points is refused.
- **`remove` and the service commands** change the same procedure, `stopRouted` in `internal/deploy`. Step 5 begins when the service commands are merged.

## Progress and decisions

**2 January 2027.** The plan is written. Its order follows the answer of the maintainer: the three commands, the withdrawal of routes in `remove`, then the routes of stateful services.

**2 January 2027.** Step 1, `ingress logs`. It uses the reading, the line limits and the end of `logs`, in `internal/cli`. A server without an ingress container ends the command with exit class 4 and the code `ingress.not_installed`, and a server that cannot be read with 1, which wins (CLI-029). The container is found by its label and its name, as the observation of a deployment finds it, without the state directory. Once `ingress setup` exists, the remedy of the error names it.

**2 January 2027.** Step 2, `ingress status`. `internal/ingress` makes the report of one server without a lock, and `internal/cli` writes it as text and as the document `ingress-status/v1`. The comparison of the settings (ING-011) lies in `internal/ingress`, so that step 4 uses it in the preflight phase. Open: `--internal-ca` is refused until TLS-012, which belongs to Release 1, is built (ING-040-6); the issuer and the expiry of a certificate belong to TLS-010; ING-040-7 needs `ingress upgrade`, and its form is tested. The command `status` still shows the state of an ingress and of routes as unknown; it can use the same report.

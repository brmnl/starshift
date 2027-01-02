# Stateful services on another server

A stateful service has one instance, on the server that its key `servers` names. `starshift` never moves, copies or replicates its data ([DAT-044](../spec/09-stateful-services-and-storage.md)). When the configuration names another server while the former one still holds the container or the record of the service, `deploy` ends with the error `service.on_another_server` and creates nothing. This page describes what to do.

In the examples the project is `shop`, the environment `default`, the service `db` with the managed volume `pgdata`, the former server `db1` and the new one `db2`. Its container is then `shop-default-db`, and its volume `shop-default-pgdata`.

## Move a stateful service to another server

The service is not available from step 1 to step 7. Try the procedure with a copy of the data first.

1. Stop what writes to the service, then the service itself. On `db1`: `docker container stop shop-default-db`. A deployment does not start it again. Where the tools of the service need it running for a backup, make the backup of step 2 before this step, after every writer has stopped.
2. Back up the data with the tools of the service, and keep the backup in a place that is on neither server.
3. Restore the data into a volume on `db2`, with the tools of the service: for example `docker volume create db-data` on `db2`, and a container of the same image that mounts the volume and reads the backup.
4. Declare that volume in the configuration. It was created by hand, so it is external: an entry with `external: true` under the top-level key `volumes`, and its name in the `volumes` of `db`.
5. Change the key `servers` of `db` to `db2`.
6. Remove the service from `db1`: `starshift remove --servers db1 --services db`. This removes the container and the record of `db`, and nothing else of the project; its volume stays.
7. Deploy: `starshift deploy`. The plan states `create from the configuration` for `db` and that the external volume exists. A notice of new, empty storage means that step 4 is not complete: do not confirm the plan.
8. Verify the data through the service and through the application.
9. Only then delete the former volume: `starshift volume remove pgdata --servers db1`. The plan shows what is deleted, and the deletion cannot be undone. Until then it is the way back: change `servers` and `volumes` back, remove the service from `db2` and deploy.

## Go on without a server that is lost for good

A first creation needs every server of the inventory, so a lost server refuses it.

1. Remove the server from the inventory: its entry under `servers`, and its name in every service.
2. Restore the data from a backup into a volume on the new server, as in steps 3 to 5 above. The volume of the lost server is lost with it.
3. Deploy.

From then on `starshift` does not see the former server. It must not be brought back with the service running: nothing would report the second instance, and both would take writes. Before such a machine is connected again, delete the container on it.

# Scroll examples

These Scrolls demonstrate named volumes, persistent commands, finite Jobs,
and game or HTTP ports. Validate an example locally, then push it to a registry.
Once provisioned through Druid, use the CLI to inspect and run declared commands.

```sh
druid validate --strict ./examples/static-web
druid push "$SCROLL_REPOSITORY:$SCROLL_TAG" ./examples/static-web
druid inspect "$DEPLOYMENT_ID"
druid ports "$DEPLOYMENT_ID"
```

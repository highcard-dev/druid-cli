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

## Share one running service

Run `node examples/shared-counter/data/game/server.cjs` and open
`http://localhost:8080` in two windows. Tapping either button updates both
windows through a server-sent event. The score resets on restart.

```sh
druid validate --strict ./examples/shared-counter
druid push "$SCROLL_REPOSITORY:$SCROLL_TAG" ./examples/shared-counter
```

The plan contains scroll.yaml and one data/game layer with server.cjs and
public/index.html. Deploy the returned artifact once. Check /health on its
HTTPS URL and open that same URL in both browsers. This demo deliberately
sets access to public. Anyone who can reach the URL can change the score.

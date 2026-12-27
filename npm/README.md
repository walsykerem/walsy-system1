# walsy-system1

Local MCP relay that routes LLM calls through System One decisions.

```
npx walsy-system1 -transport dashboard -listen 5151
```

Set `WALSY_SO_MODE` to `advisory` or `enforcing` before starting. See the
[repository README](https://github.com/walsykerem/walsy-system1#readme) for
configuration and MCP client wiring.

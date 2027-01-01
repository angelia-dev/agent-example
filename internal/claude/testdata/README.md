# Transcripts

Each file in `transcripts/` holds the answers of the Messages API for one event, in order. The tests serve them from a local HTTP server, so the SDK parses them as it parses real ones.

**All of these files are hand-written.** They follow the API reference; none was recorded from the API. Ids, signatures and token counts are made up.

The `injection_*` files show the worst case: a model that obeys the hostile notes. They test the harness, not the model, so they stay hand-written.

`migrate.json` can be replaced by a recording:

```sh
ANTHROPIC_API_KEY=... make record   # calls the API and costs money
```

When you do that, update this file. Before it writes, the recorder refuses an answer that contains a string shaped like a secret. A test checks every fixture of the repository for the same shapes.

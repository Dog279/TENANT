# Change: a JSON shape is asked for with `response_format` (TEN-735)

Distillation, consolidation, reflection and the soul nudge want JSON back. They used to send
their schema as `guided_json`, to every provider on the `vllm` backend. A server that refused
the field answered 400, there was no second try, and memory consolidation failed on every
pass.

## What vLLM does with each field

vLLM's documentation says the `guided_*` fields were removed in v0.12.0. It names
`response_format` of type `json_schema`, and `structured_outputs`, in their place.

Measured for this change on one self-hosted vLLM server, a build newer than that:

| Sent | Answer |
|---|---|
| `guided_json` | 200; the field was ignored |
| `response_format` with a schema | 200; the server added the schema to the prompt |
| `response_format` with an unknown `type` | 400 |

A server that ignores the field and one that refuses it both exist, so the jobs have to work
without it.

## The rule

- **Who is sent the field.** Only a profile with `supports_grammar`. The wiring sets that for
  provider kind `vllm` alone.
- **One field, one retry.** If the server answers 400 or 422 to a request that carried
  `response_format`, the same request is sent once more without it.
- **What is remembered.** If the second request works, the backend instance stops sending the
  field and logs `model/2015` once. A restart or a model switch makes a new instance, which
  tries again.
- **When both fail,** the first error is returned and nothing is remembered: the field was not
  the problem.
- **What is not retried.** A context overflow, any other status, and a server that cannot be
  reached.

Every other provider kind on this backend is sent no shape field. `guided_json` was a field
they did not know. `response_format` is one they may know and refuse, perhaps with a status
that gets no retry, and nobody has checked what each of them does. They lose nothing that was
known to work.

The jobs do not depend on the field. Each asks for JSON in its prompt, takes the first
balanced `{...}` out of the reply and parses that. The schema makes a good reply likelier; it
is never trusted.

The code is in `internal/model/backend/vllm/schema.go`.

## Known limits

| Limit | What it means | What would lift it |
|---|---|---|
| Only a profile with `supports_grammar` is sent the schema | A hosted provider that takes `json_schema`, and a vLLM server set up as `openai-compat`, get no constrained output | A flag per provider kind, once each is checked |
| There is one field to try | A vLLM server without `json_schema` gets no constrained output | A short list of fields in `schema.go` |
| A refusal is a 400 or 422 that does not read as a context overflow | A server that refuses another way still fails the call | Adding the case once one is seen |
| One refusal turns the field off for the backend instance | A refusal caused by one schema drops the constraint for the others | Remembering it per schema |
| A streamed request with a schema has no retry | Nothing streams with a schema today | The same retry in `generateStream` |

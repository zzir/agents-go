# Image input (attachments)

Paste an image into the workbench composer or choose one from the **+**
menu. The workbench stores the file and sends it as `input_image` to a
vision model. Enable both settings before uploading.

1. Under **Settings → Administration → Server settings → Image uploads**,
   configure an S3-compatible bucket for image storage. Without it the upload
   endpoint returns 503.
2. In the agent editor, check **Tools & access → Accept image input**
   for a model that supports vision and save the agent. A run carrying images
   without this option fails its pre-flight with a config error.

## Configuring the bucket

The bucket must allow **anonymous public reads** — the URLs are stable and
unsigned by design, so anyone holding a link can read the image
([decisions §5.42](../explanation/decisions.md#542-image-attachments-use-public-s3-urls)).
**Save** applies **Path-style addressing** together with the other bucket fields.
It checks the bucket end to end before storing a non-empty configuration
and identifies the stage that failed. Open the arrow next to **Save** to
**Test** without saving or **Clear** the configuration after confirmation
([invariant 58](../explanation/workbench-invariants.md#images-and-attachments)).

| Setting | Cloudflare R2 | AWS S3 | MinIO |
|---|---|---|---|
| S3 endpoint | `https://<account>.r2.cloudflarestorage.com` | `https://s3.<region>.amazonaws.com` | `http(s)://<host>:9000` |
| S3 region | `auto` | the bucket's region | `auto` |
| Path-style addressing | off | off | **on** |
| Public base URL | the bucket's `r2.dev` URL or a custom domain | `https://<bucket>.s3.<region>.amazonaws.com` | `<endpoint>/<bucket>` |

- **R2**: enable public access on the bucket (or front it with a CDN domain).
- **AWS**: turn off "Block public access" and add a public-read bucket policy
  for `arn:aws:s3:::<bucket>/attachments/*`.
- **MinIO**: `mc anonymous set download <alias>/<bucket>` — and note the
  public base only works if the model provider can reach the host, so an
  internal-network MinIO cannot serve a cloud model.

The server removes unsent uploads after 24 hours
([invariant 57](../explanation/workbench-invariants.md#images-and-attachments)). An expiration
rule for the whole `attachments/` prefix also deletes images still in use
by saved conversations.

## Using it

With both settings enabled, PNG or JPEG images pasted into the composer or picked
through **+ → Image…** queue on a thumbnail strip (up to 8 per message,
10 MiB each). If **Image…** is missing or disabled, check the two settings
above and reload the page. A failed upload shows the filename with separate
**Retry upload** and **Remove image** buttons. Retry before sending if
the agent needs that image. Only successfully uploaded images go with
the message.

Select a thumbnail in the transcript or focus it and press Enter to
enlarge it. Escape returns focus to the thumbnail. An image-only message
has no text to copy.

The browser downscales larger images to 1568px on the longest side before
uploading. Direct API uploads must already fit within 8000px per side and
10 MiB.

For the API, set `SESSION_ID` to the target session ID. Upload the image
and use the returned `id` and your agent ID in the second request.

```bash
curl -H "Authorization: Bearer $TOKEN" -F file=@shot.png http://localhost:9527/api/v1/attachments
# → {"id":"…","url":"https://…","mime":"image/png","size":…}

curl -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"input":"What is in this screenshot?","attachment_ids":["<id>"],"agent_config_id":"<agent-id>"}' \
  "http://localhost:9527/api/v1/sessions/$SESSION_ID/runs"
```

`GET /api/v1/attachments/config` reports whether storage is configured and the
limits a client should apply before uploading; `DELETE /api/v1/attachments/<id>`
drops an upload you changed your mind about. The refusals, the storage-section
write (`PUT /api/v1/attachments/storage` — one value, admin-only, a masked
`secret_access_key` keeping the stored one) and the key list are in
[the wire surface](../reference/protocol.md#attachments--apiv1attachments) and
the [configuration reference](../reference/configuration.md#runtime-settings).

## What to know

- **Preserve object keys when moving buckets.** The workbench resolves
  image references against the current public base URL for each model
  request ([invariant 56](../explanation/workbench-invariants.md#images-and-attachments)). A missing
  attachment record or empty base URL yields `[image unavailable]`. If the
  URL resolves but the object is missing or unreachable, the run can fail
  with a download error.
- Attachments ride a session's messages only; task spawns, workflow steps and
  mid-run injections are text-only.
- **Traces** show them too: a generation span lists the attachments its input
  references beside the payload, so the user message in the trace renders its
  pictures as the timeline does; a tool result's images render from their own URLs.
- Pick a model that accepts image URLs. The Chat Completions adapter maps
  user images to `image_url` parts and requires text-only tool results.
  The ChatGPT-login (Codex) backend downloads image URLs server-side.

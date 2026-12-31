Unmodified copies of ext's web fixtures, which define the browser wire:

| File | Source in webong/ext at `ef23c1765b5bc23086fecb1d8416e5ef078e6bee` |
| --- | --- |
| `management/v1/protocol.json` | `tests/fixtures/web/management/v1/protocol.json` |
| `cookie/v2/cookie.json` | `tests/fixtures/web/cookie/v2/cookie.json` |

To update, copy both files from one ext commit, change the commit above and run
`go test ./src/internal/browsermanage/browserwire`.

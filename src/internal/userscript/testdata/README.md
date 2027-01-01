Unmodified copies of ext's fixtures, which define the userscript rules, revision digest and stored record:

| Directory | Source in webong/ext at `df8ad61fbbf7901f0cc7fbaba7d205ecf28df49b` |
| --- | --- |
| `v1alpha1` | `tests/fixtures/web/userscript/v1alpha1` |
| `store` | `tests/fixtures/web/userscript/store` |

To update, copy them from one ext commit, change the commit above and run
`go test ./src/internal/userscript`.

Left out, because Cymonkey has no code for them: `metadata.json`, `compatibility.json` and
`replay.json`.

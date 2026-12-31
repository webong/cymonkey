Unmodified copies of ext's model contracts:

| Directory | Source in webong/ext at `99b12b15573d3b877b873c31fb1b8fd5426a55f5` |
| --- | --- |
| `src/console/inference/testdata/v1` | `tests/fixtures/intelligence/inference/v1` |
| `src/console/realtime/realtimewire/testdata/v1` | `tests/fixtures/intelligence/realtime/v1` |
| `pkg/content-onnx/tensor/testdata/v1` | `tests/fixtures/intelligence/tensor/v1` |
| `pkg/content-onnx/testdata/store` | `tests/fixtures/intelligence/model/v1/store` |

The `contract_gen.go` beside each is generated from the same commit. To update,
copy the files from one ext commit, change the commit above, regenerate from an
ext checkout and run the tests of the four packages:

```sh
python3 scripts/contractgen.py go tests/fixtures/intelligence/inference/v1 \
  --package inference --out <cymonkey>/src/console/inference/contract_gen.go
```

The packages are `inference`, `realtimewire` and `tensor`.

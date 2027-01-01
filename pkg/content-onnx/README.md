# Cymonkey ONNX content plugin

This executable implements `content.provider@v1` for YOLO detection. Its
current model profile accepts one YOLO detection graph with artifact role
`yolo`, file extension `.onnx`, and capability `object.detect`.

The plugin shares image preprocessing, YOLO output decoding, non-maximum
suppression, and observation mapping across the local ONNX Runtime and Ext
tensor provider paths.

## Build and package

```sh
go -C pkg/content-onnx build -o /path/to/package/provider .
```

Generate `plugin.json` beside the binary, then install it:

```sh
cymy plugins manifest --type content --name onnx --version 1.0.0 \
  --command /path/to/package/provider
cymy plugins install --manifest /path/to/package/plugin.json
```

## Model

Example `model.json` beside `yolo11n.onnx`:

```json
{
  "apiVersion": "content.model/v1",
  "name": "yolo11n",
  "version": "1.0.0",
  "plugin": "onnx",
  "capabilities": ["object.detect"],
  "artifacts": [
    {"role": "yolo", "file": "yolo11n.onnx", "sha256": "<sha256>"}
  ]
}
```

During installation the configured backend checks that the graph supports the
image input and detection output layout. The inspection runs in a short-lived
plugin process before Cymonkey publishes the model version.

## Configuration

```yaml
apiVersion: cymonkey.content-config/v1alpha1
adapters:
  - id: local-yolo
    plugin: onnx
    model: yolo11n@1.0.0
    settings:
      runtimeLibrary: /absolute/path/to/libonnxruntime.dylib
      executionProviders: '[{"name":"coreml"},{"name":"cpu"}]'
      confidenceThreshold: "0.25"
      nmsThreshold: "0.45"
```

`runtimeLibrary` is optional when ONNX Runtime can be located normally. The
ordered `executionProviders` setting accepts `cuda`, `tensorrt`, `openvino`,
`coreml`, and `cpu`. CPU is added as the fallback when omitted. The selected
ONNX Runtime library must include every configured accelerator.

Core ML here is an ONNX Runtime execution provider for a compatible `.onnx`
graph. It does not load `.mlmodel`, `.mlpackage`, or `.mlmodelc` artifacts.

## Ext tensor provider

Install a sealed `ext.intelligence.tensor/v1` provider that runs `.onnx` models. Any adapter that
does will do: it is started, trusted and called over Ext, and its package ID is the provider's name.
Use the package ID and reviewed directory digest reported by
`ctn model provider list`. Set `packageRoot` to the absolute path of the
Ext package store that contains the installed provider.

```yaml
apiVersion: cymonkey.content-config/v1alpha1
adapters:
  - id: ext-yolo
    plugin: onnx
    model: yolo11n@1.0.0
    settings:
      extProvider: >-
        {"packageRoot":"/absolute/path/to/ext-packages",
         "packageID":"onnxruntime","packageDigest":"<reviewed-lowercase-hex-sha256>",
         "inputShape":[1,3,480,640],"outputShape":[1,84,6300]}
```

Use the tensor shapes from the chosen export. This path supports one
batch-one NCHW float32 image input and one float32 YOLO output, with a
16 MiB tensor limit per direction. If the export takes images of any size, `inputShape`
is the size to run it at. If its number of boxes varies, put 0 for it, as in
`"outputShape":[1,84,0]`; the other dimension is then the channels. Add `"device"` to choose where the model runs:
`cpu`, `gpu`, `npu` or `neuralEngine`. Without it the provider decides. A provider
that can't use the device refuses the model when it is installed, and never runs it
elsewhere instead. `"values"` holds the adapter's own settings, such as
`{"library":"/absolute/path/to/a/runtime"}`, which it reads as `EXT_ADAPTER_VALUE_LIBRARY`.
The adapter inherits nothing else from Cymonkey's environment but `PATH`. The original `runtimeLibrary` and `executionProviders`
settings select the local path.

Cymonkey verifies the package against the configured digest, stages the
approved ONNX artifact in a private Ext model store, and authorizes inference
for that exact model. Use the host library from Cymonkey's normal Ext engine
installation. The provider probes the configured graph during model inspection
and checks the returned tensor shape before decoding each inference result.

Use the local path when you need something the Ext provider doesn't have:

- **Acceleration and macOS.** Until Ext's next Windows library release, the ONNX provider runs on
  the CPU, on Windows and Linux only. After it, the provider also runs on macOS, where it has `gpu`
  and `neuralEngine`. It has neither CUDA, TensorRT nor OpenVINO.
- **An export whose output shape isn't fixed.** The ONNX provider refuses one until the same release.
- **The highest frame rates.** Each call sends the tensors to the provider's process and back. For a
  640x640 image that adds about 25 ms.

On 2027-01-01 both paths gave the same five detections, with no difference in confidence or
boxes, for a 640x640 `yolo11n` export and Ultralytics' `bus.jpg`. That was ONNX Runtime 1.31.0
on the CPU of an Apple silicon Mac, in an arm64 Linux container.

On an M3 Pro, a macOS provider built with Ext's unreleased library also gave the same five. On `cpu`
there was no difference, and `gpu` passed the parity test. `neuralEngine` computes in 16-bit floats:
confidence differed by up to 0.007 and boxes by up to 0.6 pixels, which is more than that test allows.

The opt-in parity test exercises both provider paths against the same model
and image. It expects a YOLO export with the shapes above, or the height and width in
`CYMONKEY_CONTENT_ONNX_SIZE`, such as `640x640`. `CYMONKEY_CONTENT_EXT_DEVICE` names the
Ext provider's device, and `CYMONKEY_CONTENT_EXT_VALUES` holds its `values` as JSON. Set the paths to a
compatible sealed provider and the same CPU runtime used by the local path.

```sh
CYMONKEY_CONTENT_EXT_PARITY=1 \
CYMONKEY_CONTENT_ONNX_MODEL=/absolute/path/to/yolo11n.onnx \
CYMONKEY_CONTENT_ONNX_IMAGE=/absolute/path/to/bus.jpg \
CYMONKEY_CONTENT_ONNX_RUNTIME_LIBRARY=/absolute/path/to/libonnxruntime \
CYMONKEY_CONTENT_EXT_PACKAGE_ROOT=/absolute/path/to/ext-packages \
CYMONKEY_CONTENT_EXT_PACKAGE_ID=onnxruntime \
CYMONKEY_CONTENT_EXT_PACKAGE_DIGEST='<reviewed-lowercase-hex-sha256>' \
EXT_PLEDGE_LIBRARY=/absolute/path/to/libext_pledge_host \
go -C pkg/content-onnx test -run '^TestExtProviderYOLOParity$' -count=1 -v
```

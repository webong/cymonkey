module cymonkey-content-plugin-onnx

go 1.26.5

require github.com/yalue/onnxruntime_go v1.35.0

require github.com/webong/ext/pkg/ext-go/engine v0.7.0

require (
	github.com/webong/ext/pkg/ext-go/cengine v0.2.0
	github.com/webong/ext/src/ctn v0.1.0
)

require jangolova v0.0.0

require github.com/ebitengine/purego v0.11.3 // indirect

replace jangolova => ../../res/jangolova

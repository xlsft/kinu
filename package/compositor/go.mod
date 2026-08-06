module github.com/xlsft/kinu/package/compositor

go 1.25.0

require (
	github.com/neurlang/wayland v0.4.3
	golang.org/x/sys v0.47.0
)

require (
	github.com/xlsft/kinu/package/ipc v0.0.0
	github.com/yalue/native_endian v1.0.2 // indirect
)

replace github.com/xlsft/kinu/package/ipc => ../ipc

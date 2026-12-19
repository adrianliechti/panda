# Scout: the scout engine (Go, built as a C archive) in a native macOS
# app (Swift, AppKit and Core Animation).
#
#   make        build build/Scout.app
#   make run    build and open it
#   make bench  scroll a page and print how smooth that was (URL=...)

APP     := build/Scout.app
ENGINE  := build/engine/libscoutengine.a
URL     ?= https://en.wikipedia.org/wiki/Giant_panda

# the engine and the scout packages it is built from (and the web
# inspector's frontend, which it embeds)
GO_SOURCES := $(wildcard engine/*.go engine/*.svg ../../internal/avif/quant.bin ../../devtools/frontend/*) $(shell find ../.. -path ../../examples -prune -o -name '*.go' -not -name '*_test.go' -print)
SWIFT_SOURCES := $(wildcard Sources/Scout/*.swift) Sources/ScoutEngine/include/scout.h Package.swift

.PHONY: all engine run bench test clean

all: $(APP)

engine: $(ENGINE)

$(ENGINE): $(GO_SOURCES) go.mod Sources/ScoutEngine/include/scout.h
	MACOSX_DEPLOYMENT_TARGET=14.0 go build -buildmode=c-archive -trimpath -o $@ ./engine

.build/release/Scout: $(ENGINE) $(SWIFT_SOURCES)
	swift build -c release

ICONS := build/icons/AppIcon.icns build/icons/AppIconDark.icns

# the icons, light and dark, drawn from the mascot (one rule makes both)
build/icons/AppIcon.icns: engine/mascot.svg Tools/icon.swift
	swift Tools/icon.swift engine/mascot.svg build/icons
	iconutil -c icns -o build/icons/AppIcon.icns build/icons/AppIcon.iconset
	iconutil -c icns -o build/icons/AppIconDark.icns build/icons/AppIconDark.iconset

build/icons/AppIconDark.icns: build/icons/AppIcon.icns

$(APP): .build/release/Scout Resources/Info.plist $(ICONS)
	rm -rf $@
	mkdir -p $@/Contents/MacOS $@/Contents/Resources
	cp Resources/Info.plist $@/Contents/
	cp .build/release/Scout $@/Contents/MacOS/
	cp $(ICONS) $@/Contents/Resources/
	codesign --force --sign - $@ >/dev/null 2>&1 || true

run: $(APP)
	open $(APP)

bench: $(APP)
	mkdir -p build/bench
	SCOUT_BENCH=$(URL) SCOUT_BENCH_OUT=build/bench $(APP)/Contents/MacOS/Scout

test:
	go test ./engine

clean:
	rm -rf build .build

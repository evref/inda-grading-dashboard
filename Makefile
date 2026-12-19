BIN := inda-dashboard
PREFIX ?= $(HOME)/.local/bin

AGENT_LABEL := local.inda.dashboard
AGENT_PLIST := $(HOME)/Library/LaunchAgents/$(AGENT_LABEL).plist
GUI := gui/$(shell id -u)

SETTINGS := $(HOME)/.config/inda-dashboard/settings.json

.PHONY: build install check-macos install-agent uninstall-agent settings test

build:
	go build -o $(BIN) ./cmd/inda-dashboard

install: build
	mkdir -p $(PREFIX)
	# Remove first: overwriting a signed binary in place makes macOS kill it.
	rm -f $(PREFIX)/$(BIN)
	cp $(BIN) $(PREFIX)/$(BIN)
	# Restart the always-on dashboard, if installed, so it runs the new binary.
	launchctl print $(GUI)/$(AGENT_LABEL) >/dev/null 2>&1 && launchctl kickstart -k $(GUI)/$(AGENT_LABEL) || true

check-macos:
	@test "$$(uname)" = Darwin || { echo "Starting at login only works on macOS"; exit 1; }

# Keep the dashboard running: starts at login, restarts if it dies.
install-agent: check-macos install
	mkdir -p $(dir $(AGENT_PLIST)) $(HOME)/.cache/inda-dashboard
	sed -e 's|@PREFIX@|$(PREFIX)|g' -e 's|@HOME@|$(HOME)|g' launchd/inda-dashboard.plist.in > $(AGENT_PLIST)
	launchctl bootout $(GUI)/$(AGENT_LABEL) 2>/dev/null || true
	# bootout returns before the old one is gone, and bootstrap fails until it is.
	while launchctl print $(GUI)/$(AGENT_LABEL) >/dev/null 2>&1; do sleep 0.2; done
	launchctl bootstrap $(GUI) $(AGENT_PLIST)

uninstall-agent: check-macos
	launchctl bootout $(GUI)/$(AGENT_LABEL) 2>/dev/null || true
	rm -f $(AGENT_PLIST)

# Create the settings file to fill in. Never overwrites an existing one.
settings:
	mkdir -p $(dir $(SETTINGS))
	test -e $(SETTINGS) || cp settings.example.json $(SETTINGS)
	@echo "Fill in $(SETTINGS)"

test:
	go test ./...

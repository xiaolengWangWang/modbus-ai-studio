# Modbus AI Studio v2.6.0 compact desktop GUI

Keep one workspace and the existing read/write interaction. Do not add a sidebar or a separate control workbench.

- Always show protocol, IP, Port and response timeout for network connections; replace IP/Port with serial settings for serial modes.
- Lock endpoint and protocol when connected; keep response timeout editable, Enter applies and saves it.
- Keep New read window, Pause all, Read-only and simulator status/selection in the action row. Simulator selection remains visible to prevent confusion between simulated and real devices.
- Move protocol recognition, register probe, station scan, import, history and AI tools to the existing native menus.
- Compact typography (12 logical units), reduced table padding, data-first split, independently buffered acquisition/control packet tabs and log tab.
- Collapsible bottom area, draggable splitter and remembered visibility. Shared field inspector and unchanged recording/protocol paths.
- Preserve existing keyboard shortcuts, Chinese fonts, theme contrast and DPI scaling.

Acceptance: existing regression suite plus live-tab isolation, fold/unfold buffering, menu reachability, visible endpoint text and online timeout changes. Confirm real Windows/macOS snapshots before release. Release candidate uses version 2.6.0. Publication requires successful CI, packaging, checksum validation and release verification.

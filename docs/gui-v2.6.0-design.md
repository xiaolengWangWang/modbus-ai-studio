# Modbus AI Studio v2.6.0 GUI design — phase 1

This feature branch is a desktop UI design proposal based on the v2.5.0
release candidate. The application release version is unchanged until the
new design is accepted and a new release is prepared.

## Design
- Keep the native Fyne controls, existing Modbus Poll MDI reading area,
  connection toolbar, packet inspector and keyboard shortcuts.
- Wide workspaces: left tool navigation, center reading workspace,
  resizable communication packets/logs and inspector below, status footer.
- Compact workspaces: hide the navigation rail; keep the reading area at
  full width. All new shortcuts remain reachable through More Tools or menus.
- Show the current connection, read-only/control state, poll counts,
  successful responses, errors and last normal response latency.
- The navigation delegates to the existing handlers. It cannot issue an
  automatic write or bypass the existing read-only checks.
- Use the active system/app theme, including existing light and dark themes.
- Improve the empty workspace with a short connection/reading guide.

## Acceptance
- Existing GUI regression suite passes, including 960×620 and high-DPI layout.
- Responsive navigation test covers wide/compact modes, non-overlap, access
  to diagnostics and synchronization of the read-only state.
- Inspect generated Windows/macOS screenshots before accepting the design.
- No protocol, control, recorder, Web, CLI or release pipeline change.

Further design iterations (not part of this commit): redesign the register
definition and write-verification dialogs, typography/table spacing, packet
inspector and platform-specific theme polish.

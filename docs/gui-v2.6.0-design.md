# Modbus AI Studio v2.6.0 GUI design — two workspaces

The feature branch is based on the v2.5.0 release candidate. The application release
version is unchanged until the redesign is accepted.

## Layout
- One shared connection toolbar and two explicit page switches: data acquisition
  and device control. No duplicate navigation rail or More Tools button.
- Acquisition: existing MDI read windows and independent acquisition frames,
  logs and register/packet inspector. Switching pages does not stop polling.
- Control: selected writable target, read-only/connection state, explicit write
  confirmation, latest verification result, independent control frames and inspector.
  The existing point selection is reused; select a writable point on acquisition first.
- Both pages keep their own bounded buffers, pause, filter, selection and clear.
  Control baseline and explicit readbacks are classified by the existing Packet.IsControl.
- Less frequent tools remain in native File, Connection, Read, Control, Debug,
  Window, View and Help menus. Keep existing shortcuts.
- Use existing Fyne light/dark themes, native window sizing and menus.

## Validation
- Regression tests cover both page switches at wide/compact sizes, no packet mixing,
  independent selection/pause/clear, native menu reachability and read-only guard.
- Inspect platform snapshots before merging. No change to protocol formats,
  recorder schema, Web or CLI; the historical viewer retains its category switch.
- Detailed grouped control-history search, manual control target form and visual
  redesign of subordinate dialogs remain later work. Latest result is not a
  replacement for the persistent control history.

# Splixo Native Design

## Visual Direction

Splixo uses a restrained dark control-room interface for a desktop network utility.
The surface is quiet and information-led, with cyan reserved for active controls and
product identity. Status meanings remain explicit through text and semantic colors.

## Color

- Canvas: `#090D12`
- Sidebar: `#0D131A`
- Panel: `#111820`
- Raised panel: `#161F29`
- Primary ink: `#F4F7F8`
- Muted text: `#93A0A8`
- Dividers: `#26323D`
- Product accent: `#35C4D8`
- Bright accent: `#62D7E6`
- Accent tint: `#14333A`
- Success: `#64D89B`
- Danger: `#F08A8A`
- Violet accent: `#8B7CF6`

Do not use decorative gradients or glass effects. Elevation is conveyed by shallow
boundaries and soft, offset shadows on the rare elements that need emphasis.

## Typography

Use Segoe UI throughout. Page titles use 28px SemiBold, section titles use 17px
SemiBold, body copy uses 14px, and compact status text uses 11-12px.

## Layout

- A 72px top application bar carries the Splixo mark, connection status, and transfer
  URL entry.
- A persistent 210px left workspace navigation separates Overview, Downloads, and
  Torrents.
- Main content has 28px horizontal padding and a 22px top margin.
- Dense operational information is placed in border-separated panels and grids rather
  than nested cards.
- Desktop controls remain native WPF controls and use platform-standard focus and
  keyboard behavior.

## Components

- Primary actions use cyan with dark foreground text and an 8px corner radius.
- Secondary actions use raised panels with 1px divider borders.
- Tab destinations use a 9px selected-state surface and cyan accent text.
- Data grids use 42px headers, 44px rows, horizontal dividers, and alternating rows.
- Router and proxy controls retain visible labels and textual status descriptions.

## States

Connected state uses green. Unavailable or disconnected state uses red or muted text.
Disabled controls lose opacity and remain visually distinct. Errors use plain readable
text and remain actionable without moving layout unexpectedly.

# DESIGN — Loud Alarm Clock

## Mode: Operate (task UI) with one Experience moment (the ringing overlay)

## Visual world
- "Annunciator panel / cockpit": near-black background (#0B0B0D), one alarm-red accent (#FF3B30) that is the ONLY color; idle = cool neutral, ringing = red.
- Oversized numerals (tabular), JetBrains Mono / system mono for time, Inter for labels.
- Rounded cards (16px radius), subtle borders (rgba white 8%), generous padding.
- Equal edges, one section per screen. No gradients except a soft red glow on the ringing state.

## Surfaces
1. Dashboard: giant clock, status LED + state label, ARM (solid red primary) / RING NOW (outline red), alarm list (time, days, label, ON/OFF, EDIT, DEL), "+ ADD ALARM" (outline), footer status + refresh.
2. Alarm editor: large HH:MM with up/down steppers (hour ±1, minute ±5), weekday chips (S M T W T F S; empty = every day), label input, SAVE (solid red) / CANCEL.
3. Ringing state: STOP becomes the solid red primary, SNOOZE neutral; card border + LED turn red.

## Accent rule
Alarm-red is the ONLY color. Armed/ringing = red; disarmed = muted neutral. No green.

## Typography
- All type is JetBrains Mono (instrument/mono look); bundled in the derivation.
- Clock: 104px on the dashboard, 80px in the editor; heading 16; body 13-17; caption 11-12.

## Color tokens
- bg: #0B0B0D; surface: #131316; surface2: #1C1C20; border: rgba(255,255,255,0.08)
- text: #F5F5F4; muted: #8E8E93; accent: #FF3B30; accent-press: #D92C22
- card radius 24px; rows 14px

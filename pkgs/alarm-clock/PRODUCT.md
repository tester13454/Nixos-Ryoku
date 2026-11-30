# PRODUCT — Loud Alarm Clock

## What it is
A loud, unmissable alarm clock for NixOS/Hyprland: a resident daemon (`alarmd`) that owns scheduling + audio + sink rotation, and a bold graphical controller (`alarm-gui`).

## Who it is for
The operator (single user) who needs a 4 AM alarm that cannot be slept through: max volume, rotating audio interfaces, escalating sirens.

## Core job
Wake the user. If one output (moondrops) doesn't wake them, rotate to the next.

## Non-goals
Multi-user, cloud sync, mobile companion (v1).

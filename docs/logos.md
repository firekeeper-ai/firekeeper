# Logos in the dashboard

The dashboard can put each agent's logo before its name. The logos live in
a small font that ships inside the binary. Install it once:

```sh
firekeeper install-font          # firekeeper install-font --remove to undo
```

That copies `FirekeeperIcons.ttf` into your user font folder
(`~/Library/Fonts` on macOS, `~/.local/share/fonts` on Linux, or
`$XDG_DATA_HOME/fonts` when that is an absolute path; a relative one is
ignored). If you use Ghostty, it also adds one line to your Ghostty config
that points only the logo codepoints at the font
(`font-codepoint-map = U+E9A0-U+E9A6=FirekeeperIcons`), so your own font
stays the main one. Reload Ghostty (`Cmd+Shift+,`) and the logos appear.
Pass `--no-terminal` to leave the config alone, and `--remove` undoes
both.

In iTerm2, set Profiles > Text > "Use a different font for non-ASCII
text" to FirekeeperIcons yourself. Firekeeper never installs the font on
its own, and updating Firekeeper does not install or change it. Run
`install-font` again after an update to refresh the font.

Until the font is installed the dashboard shows a plain `●` in its place.
`FIREKEEPER_ICONS=font` forces the logos, `unicode` forces the dot, and
`off` hides both. In iTerm2, a profile not set to use FirekeeperIcons for
non-ASCII text gets a setup panel at startup that waits for you: change
the setting, press `r` to check again (the panel also previews the
logos), `enter` to continue, or `u` to use plain dots for that run. It is
best effort; it reads the iTerm2 preferences and writes nothing.
Terminal.app has no fallback-font setting, so use `unicode` or `off`
there. Windows has no `install-font` yet.

The logos are the trademarks of their owners; see
[`scripts/icon-font/NOTICE.md`](../scripts/icon-font/NOTICE.md).

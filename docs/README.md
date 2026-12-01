# Firekeeper documentation

The Firekeeper CLI is a free, open-source terminal dashboard for coding
agents running on your machine. Install it, start your agents as usual, and run
`firekeeper` in another terminal. No Firekeeper account or server is needed.
[Firekeeper Menu Bar](https://firekeeper.ai/docs/menu-bar/) and the web
dashboard ([free local mode, Firekeeper Server](https://firekeeper.ai/docs/server/),
or the [Hosted dashboard](https://firekeeper.ai/docs/hosted/)) are separate,
licensed, opt-in offerings.

**New here? [Install the CLI](https://firekeeper.ai/docs/install/), then follow the [Quick start](https://firekeeper.ai/docs/quick-start/).**
For everyday use, start with these guides:

- [About Firekeeper](https://firekeeper.ai/docs/about/): what it is, its principles, and its three views
- [Quick start](https://firekeeper.ai/docs/quick-start/)
- [How to work with Firekeeper](https://firekeeper.ai/docs/how-to-work/)
- [Understand usage](https://firekeeper.ai/docs/usage/)
- [Keyboard shortcuts](https://firekeeper.ai/docs/keyboard/)
- [Troubleshooting](https://firekeeper.ai/docs/troubleshooting/)

## Reference

- [Install the CLI](https://firekeeper.ai/docs/install/), [Build from source](https://firekeeper.ai/docs/install/source/), and [Update and uninstall](https://firekeeper.ai/docs/install/update/)
- [Machine settings](https://firekeeper.ai/docs/config/setup/), [Config file](https://firekeeper.ai/docs/config/), and [Providers and data](https://firekeeper.ai/docs/config/providers/)
- [Full reference](reference.md): providers, dashboard, reporting, and configuration
- [HTTP API](api.md) and [event schema](event.schema.json)
- [Privacy](../PRIVACY.md)

## Editing and previewing the website

The usage guides live in [landing/docs/](landing/docs/). Each guide is a
static `index.html` with shared styles in `docs.css`. No build step is
required. Pages read without JavaScript; `search.js` only adds the search box,
and it indexes the pages linked from the `/docs/` sidebar (plus `/download/`)
when a reader first opens it, so there is no index to rebuild. Keep the sidebar,
header, and previous/next links consistent on every page when adding one,
include the `search.js` script tag, and add its URL to
[landing/sitemap.xml](landing/sitemap.xml).
Installation and configuration are documented only on the website, under
`landing/docs/install/` and `landing/docs/config/`. The Markdown references
above remain the detailed technical documentation for everything else; link
to them rather than duplicating the full command reference.

Serve `docs/landing` as the site root so absolute links and assets resolve.
For example, from the repository root with Python 3 installed:

```sh
python3 -m http.server 8000 --bind 127.0.0.1 --directory docs/landing
```

Open `http://localhost:8000/docs/`. Stop the preview with Ctrl+C.
The existing [Cloudflare Pages workflow](../.github/workflows/landing.yml)
publishes this directory on changes merged to `main`; no separate docs
deployment is needed.

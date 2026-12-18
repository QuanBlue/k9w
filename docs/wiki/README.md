# Wiki source

This folder is the source of the [k9w wiki](https://github.com/QuanBlue/k9w/wiki). The `wiki`
workflow (`.github/workflows/wiki.yml`) publishes it to the wiki on every change merged to
`master`; edits made on the wiki's web page are overwritten by the next run.

- One Markdown file per page; the file name is the page name (`Getting-Started.md` is
  "Getting Started"). `_Sidebar.md` and `_Footer.md` are shown on every page.
- Include a screenshot beside each UI walkthrough. Capture the running app with demo data, keep credentials out of the frame and add alt text and a caption that explains the next action.
- Images go in `images/` and are linked relatively (`images/pods-dark.png`).
- Link pages with `[text](Page-Name)`; the wiki resolves them, GitHub's file view does not.
- Describe released behaviour only; a feature under `## [Unreleased]` in the CHANGELOG joins the
  wiki with its release.

This README is not published.

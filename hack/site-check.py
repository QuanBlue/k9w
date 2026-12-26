#!/usr/bin/env python3
"""Static site consistency, SEO, and link checker for site/ (stdlib-only)."""

from __future__ import annotations

from html.parser import HTMLParser
import json
from pathlib import Path
import re
import sys
import xml.etree.ElementTree as ET

ROOT = Path(__file__).resolve().parent.parent
SITE_DIR = ROOT / "site"
CHART_YAML = ROOT / "deploy/helm/k9w/Chart.yaml"

CANONICAL_FEATURES: list[tuple[str, str]] = [
    ("kubernetes-live-resource-usage", "Live usage columns"),
    ("kubernetes-command-bar-aliases", "Aliases and completion"),
    ("kubernetes-drill-down-navigation", "Drill down and back"),
    ("kubernetes-yaml-server-side-apply", "Server-side apply"),
    ("helm-releases-web-ui", "Helm releases"),
    ("kubernetes-multi-cluster-web-ui", "Several clusters"),
    ("kubernetes-ai-assistant", "Ask what is wrong"),
    ("kubernetes-web-ui-themes", "45 themes"),
    ("kubernetes-deep-links-urls", "URLs for everything"),
    ("kubernetes-xray-dependency-tree", "XRay"),
    ("kubernetes-bulk-actions", "Bulk actions"),
    ("kubernetes-regex-filter", "Regular expression filter"),
    ("kubectl-debug-in-browser", "Debug containers"),
    ("kubernetes-multi-terminal", "Multi-terminal"),
    ("prometheus-alertmanager-web-ui", "Alertmanager"),
    ("kubernetes-traffic-map", "Traffic map"),
    ("kubernetes-security-check", "Security check"),
]


def read_chart_version() -> str:
    text = CHART_YAML.read_text(encoding="utf-8")
    m = re.search(r'^appVersion:\s*"?([^"\r\n]+)"?\s*$', text, re.MULTILINE)
    if not m:
        raise RuntimeError(f"appVersion not found in {CHART_YAML}")
    return m.group(1).strip().lstrip("v")


def sync_site_versions(version: str) -> int:
    ver = version.strip().lstrip("v")
    changed = 0
    for page in sorted(SITE_DIR.glob("**/index.html")):
        raw = page.read_bytes()
        text = raw.decode("utf-8")
        updated = re.sub(
            r'("softwareVersion"\s*:\s*")[^"]+(")',
            rf"\g<1>{ver}\g<2>",
            text,
        )
        updated = re.sub(
            r"(Not yet claimed\. v)\d+\.\d+\.\d+( is an early release)",
            rf"\g<1>{ver}\g<2>",
            updated,
        )
        updated = re.sub(
            r"(latest:\s*v)\d+\.\d+\.\d+\)",
            rf"\g<1>{ver})",
            updated,
        )
        updated = re.sub(
            r"(k9w \(v?)\d+\.\d+\.(?:\d+|x)(\) is in early development)",
            rf"\g<1>{ver}\g<2>",
            updated,
        )
        updated = re.sub(
            r"(Not yet\. As of v)\d+\.\d+\.(?:\d+|x)(, k9w uses)",
            rf"\g<1>{ver}\g<2>",
            updated,
        )
        if updated != text:
            page.write_bytes(updated.encode("utf-8"))
            changed += 1
    llms = SITE_DIR / "llms.txt"
    if llms.exists():
        raw = llms.read_bytes()
        text = raw.decode("utf-8")
        updated = re.sub(r"(Early development \(v)\d+\.\d+\.\d+(\))", rf"\g<1>{ver}\g<2>", text)
        if updated != text:
            llms.write_bytes(updated.encode("utf-8"))
            changed += 1
    print(f"Synced site version to {ver} ({changed} file(s) updated)")
    return 0

COMPARE_SLUGS = {
    "k9s-in-browser",
    "kubernetes-dashboard-alternative",
    "lens-alternative",
    "headlamp-alternative",
}


class PageParser(HTMLParser):
    def __init__(self) -> None:
        super().__init__(convert_charrefs=True)
        self.title: str | None = None
        self.description: str | None = None
        self.canonical: str | None = None
        self.h1s: list[str] = []
        self.ids: set[str] = set()
        self.links: list[str] = []
        self.images: list[dict[str, str]] = []
        self.assets: list[str] = []
        self.jsonld: list[dict] = []

        self.nav_dd_items: list[tuple[str, str, str | None]] = []
        self.nav_mob_items: list[tuple[str, str, str | None]] = []
        self.nav_mob_panel_links: list[str] = []
        self.has_nav_mob_btn = False
        self.has_nav_mob_fallback = False
        self.has_nav_mob_group = False
        self.feature_menu_items: list[tuple[str, str, str | None]] = []
        self.card_links: list[str] = []
        self.pagers: list[list[tuple[str, str, str]]] = []
        self.faq_summaries: list[str] = []

        self._in_title = False
        self._title_buf: list[str] = []
        self._in_h1 = False
        self._h1_buf: list[str] = []
        self._in_jsonld = False
        self._jsonld_buf: list[str] = []

        self._nav_dd_depth = 0
        self._nav_mob_panel_depth = 0
        self._nav_mob_features_depth = 0
        self._feature_menu_depth = 0
        self._features_section_depth = 0
        self._pager_depth = 0
        self._current_pager: list[tuple[str, str, str]] = []
        self._in_summary = False
        self._summary_buf: list[str] = []

        self._in_a = False
        self._a_href = ""
        self._a_class = ""
        self._a_current: str | None = None
        self._a_buf: list[str] = []

    def handle_starttag(self, tag: str, attrs: list[tuple[str, str | None]]) -> None:
        attr_map = {k: (v or "") for k, v in attrs}
        if "id" in attr_map and attr_map["id"]:
            self.ids.add(attr_map["id"])

        classes = set(attr_map.get("class", "").split())

        if tag == "title":
            self._in_title = True
            self._title_buf = []
        elif tag == "meta" and attr_map.get("name") == "description":
            self.description = attr_map.get("content", "")
        elif tag == "link":
            rel = set(attr_map.get("rel", "").split())
            href = attr_map.get("href", "")
            if "canonical" in rel:
                self.canonical = href
            if href and ("stylesheet" in rel or "icon" in rel or "apple-touch-icon" in rel):
                self.assets.append(href)
        elif tag == "script":
            src = attr_map.get("src", "")
            if src:
                self.assets.append(src)
            if attr_map.get("type") == "application/ld+json":
                self._in_jsonld = True
                self._jsonld_buf = []
        elif tag == "h1":
            self._in_h1 = True
            self._h1_buf = []
        elif tag == "img":
            self.images.append(attr_map)
            if attr_map.get("src"):
                self.assets.append(attr_map["src"])
        elif tag == "summary":
            self._in_summary = True
            self._summary_buf = []

        if self._nav_dd_depth > 0:
            self._nav_dd_depth += 1
        elif tag == "div" and attr_map.get("id") == "nav-features-menu":
            self._nav_dd_depth = 1

        if (
            tag == "button"
            and "nav-mob-btn" in classes
            and "aria-expanded" in attr_map
            and attr_map.get("aria-controls") == "nav-mobile-menu"
        ):
            self.has_nav_mob_btn = True

        if tag == "details" and "nav-mob-fallback" in classes:
            self.has_nav_mob_fallback = True
        if tag == "details" and "nav-mob-group" in classes:
            self.has_nav_mob_group = True

        if self._nav_mob_panel_depth > 0:
            self._nav_mob_panel_depth += 1
        elif tag == "nav" and attr_map.get("id") == "nav-mobile-menu":
            self._nav_mob_panel_depth = 1

        if self._nav_mob_features_depth > 0:
            self._nav_mob_features_depth += 1
        elif tag == "div" and attr_map.get("id") == "nav-mobile-features":
            self._nav_mob_features_depth = 1

        if self._feature_menu_depth > 0:
            self._feature_menu_depth += 1
        elif tag == "nav" and "feature-menu" in classes:
            self._feature_menu_depth = 1

        if self._features_section_depth > 0:
            self._features_section_depth += 1
        elif tag == "section" and attr_map.get("id") == "features":
            self._features_section_depth = 1

        if self._pager_depth > 0:
            self._pager_depth += 1
        elif tag == "nav" and "pager" in classes:
            self._pager_depth = 1
            self._current_pager = []

        if tag == "a":
            href = attr_map.get("href", "")
            if href:
                self.links.append(href)
            self._in_a = True
            self._a_href = href
            self._a_class = attr_map.get("class", "")
            self._a_current = attr_map.get("aria-current")
            self._a_buf = []

    def handle_endtag(self, tag: str) -> None:
        if tag == "title" and self._in_title:
            self.title = "".join(self._title_buf).strip()
            self._in_title = False
        elif tag == "h1" and self._in_h1:
            self.h1s.append(" ".join("".join(self._h1_buf).split()))
            self._in_h1 = False
        elif tag == "script" and self._in_jsonld:
            raw = "".join(self._jsonld_buf).strip()
            if raw:
                self.jsonld.append(json.loads(raw))
            self._in_jsonld = False
        elif tag == "summary" and self._in_summary:
            self.faq_summaries.append(" ".join("".join(self._summary_buf).split()))
            self._in_summary = False
        elif tag == "a" and self._in_a:
            text = " ".join("".join(self._a_buf).split())
            if self._nav_dd_depth > 0:
                self.nav_dd_items.append((self._a_href, text, self._a_current))
            if self._nav_mob_panel_depth > 0:
                self.nav_mob_panel_links.append(self._a_href)
            if self._nav_mob_features_depth > 0:
                self.nav_mob_items.append((self._a_href, text, self._a_current))
            if self._feature_menu_depth > 0:
                self.feature_menu_items.append((self._a_href, text, self._a_current))
            if self._features_section_depth > 0 and "card-go" in self._a_class.split():
                self.card_links.append(self._a_href)
            if self._pager_depth > 0:
                self._current_pager.append((self._a_href, text, self._a_class))
            self._in_a = False

        if self._nav_dd_depth > 0:
            self._nav_dd_depth -= 1
        if self._nav_mob_panel_depth > 0:
            self._nav_mob_panel_depth -= 1
        if self._nav_mob_features_depth > 0:
            self._nav_mob_features_depth -= 1
        if self._feature_menu_depth > 0:
            self._feature_menu_depth -= 1
        if self._features_section_depth > 0:
            self._features_section_depth -= 1
        if self._pager_depth > 0:
            self._pager_depth -= 1
            if self._pager_depth == 0:
                self.pagers.append(self._current_pager)

    def handle_data(self, data: str) -> None:
        if self._in_title:
            self._title_buf.append(data)
        if self._in_h1:
            self._h1_buf.append(data)
        if self._in_jsonld:
            self._jsonld_buf.append(data)
        if self._in_summary:
            self._summary_buf.append(data)
        if self._in_a:
            self._a_buf.append(data)


def resolve_local_target(page_path: Path, ref: str, ids_by_page: dict[Path, set[str]]) -> str | None:
    if ref.startswith(("http://", "https://", "mailto:", "tel:", "data:", "javascript:")):
        return None
    path_part, _, frag = ref.partition("#")
    if not path_part:
        if frag and frag not in ids_by_page[page_path]:
            return f"broken fragment '#{frag}' in {page_path.relative_to(ROOT)}"
        return None

    target = (page_path.parent / path_part).resolve()
    if path_part.endswith("/"):
        target = target / "index.html"
    if target.is_dir():
        target = target / "index.html"

    # CI copies top-level assets/ into the published site/ root.
    if not target.exists() and target.is_relative_to(SITE_DIR):
        rel = target.relative_to(SITE_DIR)
        if rel.parts and rel.parts[0] == "assets":
            alt = (ROOT / rel).resolve()
            if alt.exists():
                target = alt

    if not target.exists():
        return f"broken local link '{ref}' in {page_path.relative_to(ROOT)}"
    if frag and target in ids_by_page and frag not in ids_by_page[target]:
        return f"broken fragment '{ref}' in {page_path.relative_to(ROOT)}"
    return None


def main() -> int:
    if len(sys.argv) >= 2 and sys.argv[1] == "--sync":
        ver = sys.argv[2] if len(sys.argv) >= 3 and sys.argv[2] else read_chart_version()
        return sync_site_versions(ver)

    expected_version = read_chart_version()
    errors: list[str] = []
    pages = sorted(SITE_DIR.glob("**/index.html"))
    if not pages:
        print("No HTML pages found under site/", file=sys.stderr)
        return 1

    parsed: dict[Path, PageParser] = {}
    ids_by_page: dict[Path, set[str]] = {}
    for page in pages:
        p = PageParser()
        p.feed(page.read_text(encoding="utf-8"))
        parsed[page] = p
        ids_by_page[page] = p.ids

    titles: dict[str, Path] = {}
    descriptions: dict[str, Path] = {}
    feature_slugs = {slug for slug, _ in CANONICAL_FEATURES}
    feature_index = {slug: i for i, (slug, _) in enumerate(CANONICAL_FEATURES)}

    for page in pages:
        p = parsed[page]
        rel = page.relative_to(SITE_DIR)
        is_root = rel == Path("index.html")
        slug = "" if is_root else rel.parts[0]
        is_feature = slug in feature_slugs
        prefix = "" if is_root else "../"

        if not p.title:
            errors.append(f"{rel}: missing <title>")
        else:
            if p.title in titles:
                errors.append(f"{rel}: duplicate <title> also used by {titles[p.title]}")
            titles[p.title] = rel
            if (is_root or is_feature) and len(p.title) > 60:
                errors.append(f"{rel}: title too long ({len(p.title)} > 60): {p.title}")

        if not p.description:
            errors.append(f"{rel}: missing meta description")
        else:
            if p.description in descriptions:
                errors.append(f"{rel}: duplicate description also used by {descriptions[p.description]}")
            descriptions[p.description] = rel
            if len(p.description) < 120 or len(p.description) > 160:
                errors.append(f"{rel}: description length {len(p.description)} outside 120-160")

        expected_canonical = "https://k9w.dev/" if is_root else f"https://k9w.dev/{slug}/"
        if p.canonical != expected_canonical:
            errors.append(f"{rel}: canonical '{p.canonical}' != '{expected_canonical}'")

        if len(p.h1s) != 1:
            errors.append(f"{rel}: expected exactly 1 <h1>, found {len(p.h1s)}")

        # Check top nav dropdown canonical list
        expected_nav = [
            (f"{prefix}{fslug}/", flabel, "page" if fslug == slug else None)
            for fslug, flabel in CANONICAL_FEATURES
        ]
        if p.nav_dd_items != expected_nav:
            errors.append(f"{rel}: nav dropdown does not match canonical list")

        # Check mobile menu structure, no-JS fallback, and canonical feature list
        if not p.has_nav_mob_btn:
            errors.append(f"{rel}: missing mobile menu toggle button with aria-expanded and aria-controls")
        if not p.has_nav_mob_fallback or not p.has_nav_mob_group:
            errors.append(f"{rel}: missing mobile menu <details> fallback or expandable Features group")
        if p.nav_mob_items != expected_nav:
            errors.append(f"{rel}: mobile menu feature list does not match canonical list")
        required_mob_links = {
            f"{prefix}#features",
            f"{prefix}#install",
            "https://github.com/QuanBlue/k9w/tree/master/docs",
        }
        missing_mob = sorted(required_mob_links - set(p.nav_mob_panel_links))
        if missing_mob:
            errors.append(f"{rel}: mobile menu missing required links: {missing_mob}")

        # Check index feature cards and SoftwareApplication version
        if is_root:
            expected_cards = [f"{fslug}/" for fslug, _ in CANONICAL_FEATURES]
            if p.card_links != expected_cards:
                errors.append(f"{rel}: feature card links {p.card_links} != {expected_cards}")
            apps = [obj for obj in p.jsonld if obj.get("@type") == "SoftwareApplication"]
            if len(apps) != 1 or apps[0].get("softwareVersion") != expected_version:
                errors.append(f"{rel}: SoftwareApplication JSON-LD missing or softwareVersion != {expected_version}")

        # Check feature pages specifically
        if is_feature:
            expected_menu = [
                (f"../{fslug}/", flabel, "page" if fslug == slug else None)
                for fslug, flabel in CANONICAL_FEATURES
            ]
            if p.feature_menu_items != expected_menu:
                errors.append(f"{rel}: .feature-menu does not match canonical list")

            idx = feature_index[slug]
            expected_pager: list[tuple[str, str]] = []
            if idx > 0:
                prev_slug, prev_label = CANONICAL_FEATURES[idx - 1]
                expected_pager.append((f"../{prev_slug}/", prev_label))
            if idx < len(CANONICAL_FEATURES) - 1:
                next_slug, next_label = CANONICAL_FEATURES[idx + 1]
                expected_pager.append((f"../{next_slug}/", next_label))

            if len(p.pagers) != 2:
                errors.append(f"{rel}: expected 2 .pager navs (top & bottom), found {len(p.pagers)}")
            else:
                for pos, pager in zip(("top", "bottom"), p.pagers):
                    actual = [(href, text) for href, text, _ in pager]
                    if len(actual) != len(expected_pager):
                        errors.append(f"{rel}: {pos} pager link count {len(actual)} != {len(expected_pager)}")
                    else:
                        for (ahref, atext), (ehref, elabel) in zip(actual, expected_pager):
                            if ahref != ehref or elabel not in atext:
                                errors.append(f"{rel}: {pos} pager item ({ahref}, {atext}) != ({ehref}, {elabel})")

            # JSON-LD checks
            crumbs = [obj for obj in p.jsonld if obj.get("@type") == "BreadcrumbList"]
            if len(crumbs) != 1:
                errors.append(f"{rel}: expected 1 BreadcrumbList JSON-LD")
            else:
                items = crumbs[0].get("itemListElement", [])
                if len(items) != 3 or items[1].get("name") != "Features" or items[1].get("item") != "https://k9w.dev/#features":
                    errors.append(f"{rel}: BreadcrumbList must have 3 levels via https://k9w.dev/#features")

            apps = [obj for obj in p.jsonld if obj.get("@type") == "SoftwareApplication"]
            if len(apps) != 1 or apps[0].get("softwareVersion") != expected_version:
                errors.append(f"{rel}: SoftwareApplication JSON-LD missing or softwareVersion != {expected_version}")

            faqs = [obj for obj in p.jsonld if obj.get("@type") == "FAQPage"]
            if len(faqs) != 1:
                errors.append(f"{rel}: expected 1 FAQPage JSON-LD")
            else:
                q_names = [q.get("name", "") for q in faqs[0].get("mainEntity", [])]
                if not (2 <= len(q_names) <= 6):
                    errors.append(f"{rel}: FAQPage question count {len(q_names)} unexpected")
                for q in q_names:
                    if q not in p.faq_summaries:
                        errors.append(f"{rel}: FAQPage question not visible in <summary>: {q}")

        # Local links and assets
        for ref in p.links + p.assets:
            err = resolve_local_target(page, ref, ids_by_page)
            if err:
                errors.append(err)

        # Images have width/height/alt
        for img in p.images:
            if not img.get("width") or not img.get("height"):
                errors.append(f"{rel}: <img> {img.get('src')} missing width/height")
            if "alt" not in img:
                errors.append(f"{rel}: <img> {img.get('src')} missing alt attribute")

    # Check sitemap.xml
    sitemap_path = SITE_DIR / "sitemap.xml"
    if not sitemap_path.exists():
        errors.append("missing site/sitemap.xml")
    else:
        tree = ET.parse(sitemap_path)
        ns = {"sm": "http://www.sitemaps.org/schemas/sitemap/0.9"}
        locs = {el.text.strip() for el in tree.findall(".//sm:loc", ns) if el.text}
        expected_locs = {"https://k9w.dev/"} | {
            f"https://k9w.dev/{slug}/" for slug in (feature_slugs | COMPARE_SLUGS)
        }
        missing = sorted(expected_locs - locs)
        extra = sorted(locs - expected_locs)
        if missing:
            errors.append(f"sitemap.xml missing URLs: {missing}")
        if extra:
            errors.append(f"sitemap.xml unexpected URLs: {extra}")

    # Check llms.txt references all feature pages
    llms_text = (SITE_DIR / "llms.txt").read_text(encoding="utf-8")
    for slug, _ in CANONICAL_FEATURES:
        url = f"https://k9w.dev/{slug}/"
        if url not in llms_text:
            errors.append(f"llms.txt missing {url}")

    # Check README.md and docs/wiki/Features.md CRLF and links
    for doc_rel in ("README.md", "docs/wiki/Features.md"):
        doc_path = ROOT / doc_rel
        raw = doc_path.read_bytes()
        if b"\r\n" not in raw or re.search(rb"(?<!\r)\n", raw):
            errors.append(f"{doc_rel}: CRLF line endings not preserved")
        doc_text = raw.decode("utf-8")
        for slug, _ in CANONICAL_FEATURES:
            url = f"https://k9w.dev/{slug}/"
            if url not in doc_text:
                errors.append(f"{doc_rel}: missing link to {url}")

    if errors:
        for e in errors:
            print(f"ERROR: {e}", file=sys.stderr)
        print(f"FAILED: {len(errors)} error(s) across {len(pages)} pages", file=sys.stderr)
        return 1

    print(f"OK: checked {len(pages)} pages, {len(CANONICAL_FEATURES)} features, sitemap.xml, llms.txt, README.md, docs/wiki/Features.md")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

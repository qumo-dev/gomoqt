// @ts-check
import { defineConfig } from "astro/config";
import starlight from "@astrojs/starlight";
import starlightLinksValidator from "starlight-links-validator";

// The gomoqt documentation site, built and served by Cloudflare Pages (project
// gomoqt, connected to this repository).
export default defineConfig({
  site: "https://gomoqt.pages.dev",
  integrations: [
    starlight({
      title: "gomoqt",
      description:
        "Fast, simply designed MoQ implementation for building scalable real-time apps.",
      customCss: ["./src/styles/custom.css"],
      components: {
        SocialIcons: "./src/components/SocialIcons.astro",
        Search: "./src/components/Search.astro",
      },
      editLink: { baseUrl: "https://github.com/qumo-dev/gomoqt/edit/main/docs/" },
      head: [
        { tag: "meta", attrs: { property: "og:image", content: "/images/og-image.png" } },
      ],
      social: [
        { icon: "github", label: "GitHub", href: "https://github.com/qumo-dev/gomoqt" },
        // The qumo community server, shared with the qumo relay project.
        { icon: "discord", label: "Discord", href: "https://discord.gg/u25j99S9cZ" },
      ],
      // A broken internal link or anchor fails the build.
      plugins: [starlightLinksValidator()],
      // Grouped as Hono's docs are: getting started, then one group per package,
      // each opening with its concepts, then the external links. Groups other than the current
      // page's start collapsed.
      sidebar: [
        {
          label: "Getting Started",
          items: ["overview", "install/go", "install/ts", "demo"],
        },
        {
          label: "moqt",
          collapsed: true,
          items: [
            { label: "Concepts", slug: "moq/overview" },
            "moq/track_group_frame",
            { label: "Connect", items: ["moq/dialer", "moq/server", "moq/session"] },
            {
              label: "Publish",
              items: ["moq/publish", "moq/produce_track", "moq/announce_discover"],
            },
            { label: "Subscribe", items: ["moq/subscribe", "moq/consume_track", "moq/fetch"] },
            { label: "Operate", items: ["moq/relay", "moq/migrate", "moq/probe", "moq/errors"] },
          ],
        },
        {
          label: "msf",
          collapsed: true,
          items: [
            { label: "Concepts", slug: "msf/overview" },
            "msf/catalog",
            "msf/catalog_delta",
            "msf/timeline",
            "msf/broadcast",
          ],
        },
        // Always shown at the bottom, under a rule, as the Hextra sidebar had
        // them; Sponsor is in the header.
        {
          label: "pkg.go.dev ↗",
          link: "https://pkg.go.dev/github.com/qumo-dev/gomoqt",
          attrs: { class: "sidebar-external first" },
        },
        {
          label: "JSR (@qumo/moq) ↗",
          link: "https://jsr.io/@qumo/moq",
          attrs: { class: "sidebar-external" },
        },
        {
          label: "MoQ Lite spec ↗",
          link: "https://www.ietf.org/archive/id/draft-lcurley-moq-lite-06.html",
          attrs: { class: "sidebar-external" },
        },
      ],
      // Shell commands render without the terminal window frame, as on Hono.
      expressiveCode: {
        defaultProps: { overridesByLang: { "sh,bash,shell": { frame: "none" } } },
      },
    }),
  ],
});

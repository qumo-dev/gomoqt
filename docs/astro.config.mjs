// @ts-check
import { defineConfig } from "astro/config";
import starlight from "@astrojs/starlight";
import starlightLinksValidator from "starlight-links-validator";

// The gomoqt documentation site: built by .github/workflows/docs.yml and
// served from Cloudflare Pages (project gomoqt-docs).
export default defineConfig({
  site: "https://gomoqt-docs.pages.dev",
  integrations: [
    starlight({
      title: "gomoqt",
      description:
        "Fast, simply designed MoQ implementation for building scalable real-time apps.",
      customCss: ["./src/styles/custom.css"],
      head: [
        { tag: "meta", attrs: { property: "og:image", content: "/images/og-image.png" } },
      ],
      social: [
        { icon: "github", label: "GitHub", href: "https://github.com/qumo-dev/gomoqt" },
        { icon: "x.com", label: "X", href: "https://x.com/OD47215" },
        { icon: "discord", label: "Discord", href: "https://discordapp.com/users/daichi0828" },
      ],
      // A broken internal link or anchor fails the build.
      plugins: [starlightLinksValidator()],
      sidebar: [
        {
          label: "Get Started",
          items: [
            { label: "Home", link: "/" },
            "introduction",
            "install/overview",
            "install/go",
            "install/ts",
            "demo",
          ],
        },
        {
          label: "MoQ",
          items: [
            "moq/overview",
            "moq/dialer",
            "moq/server",
            "moq/session",
            "moq/track_group_frame",
            "moq/produce_track",
            "moq/consume_track",
            "moq/publish",
            "moq/announce_discover",
            "moq/subscribe",
            "moq/fetch",
            "moq/probe",
            "moq/migrate",
            "moq/relay",
            "moq/errors",
          ],
        },
        {
          label: "MSF",
          items: [
            "msf/overview",
            "msf/catalog",
            "msf/catalog_delta",
            "msf/timeline",
            "msf/broadcast",
          ],
        },
        { label: "Project", items: ["about"] },
        {
          label: "Links",
          items: [
            { label: "pkg.go.dev", link: "https://pkg.go.dev/github.com/qumo-dev/gomoqt" },
            { label: "JSR (@qumo/moq)", link: "https://jsr.io/@qumo/moq" },
            {
              label: "MoQ-Lite Spec",
              link: "https://www.ietf.org/archive/id/draft-lcurley-moq-lite-06.html",
            },
            { label: "Sponsor", link: "https://github.com/sponsors/qumo-dev" },
          ],
        },
      ],
    }),
  ],
});

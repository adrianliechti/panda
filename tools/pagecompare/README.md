# pagecompare

Renders pages in panda and in a local Chrome (or Chromium, or Edge) and
shows where they differ:

- `NAME.png`: panda | Chrome | the differing pixels, in red over a faded
  Chrome; `NAME-panda.png` and `NAME-chrome.png` are the two screenshots
- the elements whose boxes differ, printed and written to
  `NAME-boxes.txt`, with the computed styles that differ on them
- the uncaught page errors only panda has, with their stacks

```sh
go run ./tools/pagecompare https://example.com
go run ./tools/pagecompare -snapshot -font Arial https://www.blick.ch/
go run ./tools/pagecompare -full page.html other.html
```

Pages are URLs or local HTML files (served from 127.0.0.1 to both). Results
go to `pagecompare-out/` (`-o`).

## Reading the element list

Elements are matched by their path from `<body>` (child indexes, so
`0/1/3` is the fourth child of the second child of `<body>`). An element is
listed when its size, or its offset within its parent, differs by more
than `-tol` px (2): so a box that only moved because an ancestor or an
earlier sibling did is not listed, and the first entries in document order
are usually the causes. Under each, the computed styles (`getComputedStyle`)
that differ, as `panda ≠ chrome`. A difference such as
`grid-column-start: auto ≠ hdr` points straight at what panda got wrong.

`DOMs differ` means the two documents have different elements (scripts
ran differently): paths after the first mismatch are not compared.

## Making the comparison fair

- `-snapshot` loads the page in panda once, then gives both browsers that
  DOM as static HTML, scripts removed. The style sheets panda loaded are
  written into it as `<style>` elements (their `url()`s made absolute),
  so Chrome fetches nothing from the site but images: sites behind bot
  protection that turns headless Chrome away (neowin.net's Cloudflare)
  still compare. Both render the same input, so what differs is panda's
  CSS, layout and painting, not the site's scripts, ads or the news of
  the minute. Since the sheets are panda's serialization of the rules it
  parsed, a rule panda drops is missing for Chrome too.
- `-font Arial` forces one font on every element: panda draws text with
  its own metric-compatible fonts and loads no web fonts, so without it
  every text width differs a little.
- `-no-js` turns off the page's JavaScript in both.
- Chrome runs headless with the light color scheme and the viewport of
  `-viewport` (1440x900), as panda does.

`-full` compares whole pages (up to `-max-height` px). `-pixel-tol` sets
the per-channel color difference below which pixels count as equal (24):
text anti-aliasing differs between the engines anyway.

## Chrome

`-chrome`, else `$CHROME_BIN`, else the first Chrome, Chrome for Testing,
Chromium, chrome-headless-shell (from `npx @puppeteer/browsers install
chrome-headless-shell@stable`) or Edge in the usual places. panda's surface
follows Chrome's current version, so compare with a current one.

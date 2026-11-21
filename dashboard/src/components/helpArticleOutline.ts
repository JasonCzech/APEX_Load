import type { MarkdownBlock } from './repositoryGuideMarkdown'

export type GuideHeading = Extract<MarkdownBlock, { kind: 'heading' }>
export type GuideOutlineEntry = { heading: GuideHeading; children: GuideHeading[] }

// Past this many entries a single "On this page" list stops being scannable
// (the DSL action reference has 160), so it lists sections only and each
// section opens with an index of its own subsections.
export const HELP_OUTLINE_LONG_THRESHOLD = 15
export const HELP_OUTLINE_SECTION_INDEX_MIN = 3

function buildOutline(headings: GuideHeading[]): GuideOutlineEntry[] {
  const outline: GuideOutlineEntry[] = []
  for (const heading of headings) {
    const parent = outline[outline.length - 1]
    if (heading.level === 3 && parent?.heading.level === 2) parent.children.push(heading)
    else outline.push({ heading, children: [] })
  }
  return outline
}

/** Splits non-title Markdown blocks into body blocks plus hierarchical heading outline metadata. */
export function buildArticleOutline(blocks: MarkdownBlock[]) {
  const bodyBlocks = blocks.filter(block => block.kind !== 'heading' || block.level !== 1)
  const headings = bodyBlocks.filter((block): block is GuideHeading => block.kind === 'heading' && block.level <= 3)
  const outline = buildOutline(headings)
  const sectioned = headings.length > HELP_OUTLINE_LONG_THRESHOLD
    && outline.length > 1
    && outline.some(entry => entry.children.length >= HELP_OUTLINE_SECTION_INDEX_MIN)
  return { bodyBlocks, headings, outline, sectioned }
}

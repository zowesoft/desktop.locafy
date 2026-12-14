import { Fragment, type ReactNode } from "react";

type Block =
  | { kind: "code"; text: string }
  | { kind: "heading"; level: number; text: string }
  | { kind: "list"; ordered: boolean; items: string[] }
  | { kind: "table"; head: string[]; rows: string[][] }
  | { kind: "quote"; lines: string[] }
  | { kind: "rule" }
  | { kind: "paragraph"; text: string };

const bullet = /^\s*[-*+]\s+/;
const numbered = /^\s*\d+[.)]\s+/;

// startsBlock tells the paragraph reader where another block begins, so a
// paragraph stops at a list or a table instead of swallowing it.
function startsBlock(line: string): boolean {
  return (
    /^\s*```/.test(line) ||
    /^\s*#{1,6}\s+/.test(line) ||
    /^\s*>\s?/.test(line) ||
    /^\s*\|/.test(line) ||
    bullet.test(line) ||
    numbered.test(line) ||
    /^\s*([-*_])\s*(?:\1\s*){2,}$/.test(line)
  );
}

function cells(line: string): string[] {
  return line
    .trim()
    .replace(/^\|/, "")
    .replace(/\|$/, "")
    .split("|")
    .map((cell) => cell.trim());
}

// blocksOf reads the small part of Markdown a model writes: headings, lists,
// tables, code fences, quotes, bold, italics, inline code and links.
function blocksOf(text: string): Block[] {
  const lines = text.replace(/\r\n?/g, "\n").split("\n");
  const blocks: Block[] = [];
  let i = 0;

  while (i < lines.length) {
    const line = lines[i];

    if (line.trim() === "") {
      i++;
      continue;
    }

    const fence = /^\s*```(.*)$/.exec(line);
    if (fence) {
      const body: string[] = [];
      i++;
      while (i < lines.length && !/^\s*```\s*$/.test(lines[i])) {
        body.push(lines[i]);
        i++;
      }
      i++; // the closing fence
      blocks.push({ kind: "code", text: body.join("\n") });
      continue;
    }

    const heading = /^\s*(#{1,6})\s+(.*)$/.exec(line);
    if (heading) {
      blocks.push({ kind: "heading", level: heading[1].length, text: heading[2].trim() });
      i++;
      continue;
    }

    if (/^\s*([-*_])\s*(?:\1\s*){2,}$/.test(line)) {
      blocks.push({ kind: "rule" });
      i++;
      continue;
    }

    // A table is a row of cells above a row of dashes.
    if (
      /^\s*\|/.test(line) &&
      i + 1 < lines.length &&
      /^\s*\|?[\s:|-]*-[\s:|-]*\|?\s*$/.test(lines[i + 1]) &&
      lines[i + 1].includes("-")
    ) {
      const head = cells(line);
      i += 2;
      const rows: string[][] = [];
      while (i < lines.length && /^\s*\|/.test(lines[i])) {
        rows.push(cells(lines[i]));
        i++;
      }
      blocks.push({ kind: "table", head, rows });
      continue;
    }

    if (bullet.test(line) || numbered.test(line)) {
      const ordered = numbered.test(line);
      const pattern = ordered ? numbered : bullet;
      const items: string[] = [];
      while (i < lines.length && pattern.test(lines[i])) {
        let item = lines[i].replace(pattern, "");
        i++;
        // An indented line continues the item.
        while (
          i < lines.length &&
          /^\s{2,}\S/.test(lines[i]) &&
          !bullet.test(lines[i]) &&
          !numbered.test(lines[i])
        ) {
          item += " " + lines[i].trim();
          i++;
        }
        items.push(item);
      }
      blocks.push({ kind: "list", ordered, items });
      continue;
    }

    if (/^\s*>\s?/.test(line)) {
      const quote: string[] = [];
      while (i < lines.length && /^\s*>\s?/.test(lines[i])) {
        quote.push(lines[i].replace(/^\s*>\s?/, ""));
        i++;
      }
      blocks.push({ kind: "quote", lines: quote });
      continue;
    }

    const paragraph: string[] = [];
    while (i < lines.length && lines[i].trim() !== "" && !startsBlock(lines[i])) {
      paragraph.push(lines[i].trim());
      i++;
    }
    if (paragraph.length === 0) {
      paragraph.push(line.trim());
      i++;
    }
    blocks.push({ kind: "paragraph", text: paragraph.join(" ") });
  }

  return blocks;
}

// inline renders bold, italics, code and links inside one line of text.
function inline(text: string, keyPrefix = ""): ReactNode[] {
  const pattern = /(`[^`]+`|\*\*[^*]+\*\*|__[^_]+__|(?<!\w)\*[^*\n]+\*(?!\w)|(?<!\w)_[^_\n]+_(?!\w)|\[[^\]]+\]\([^)\s]+\))/g;
  const nodes: ReactNode[] = [];
  let last = 0;
  let match: RegExpExecArray | null;
  let index = 0;

  while ((match = pattern.exec(text)) !== null) {
    if (match.index > last) nodes.push(text.slice(last, match.index));
    const piece = match[0];
    const key = `${keyPrefix}-${index++}`;

    if (piece.startsWith("`")) {
      nodes.push(
        <code key={key} className="rounded bg-muted px-1 py-0.5 font-mono text-[0.8em]">
          {piece.slice(1, -1)}
        </code>,
      );
    } else if (piece.startsWith("**") || piece.startsWith("__")) {
      nodes.push(
        <strong key={key} className="font-semibold">
          {piece.slice(2, -2)}
        </strong>,
      );
    } else if (piece.startsWith("[")) {
      const link = /^\[([^\]]+)\]\(([^)\s]+)\)$/.exec(piece);
      const href = link?.[2] ?? "";
      const safe = /^https?:\/\//i.test(href);
      nodes.push(
        safe ? (
          <a
            key={key}
            href={href}
            target="_blank"
            rel="noreferrer"
            className="underline underline-offset-2"
          >
            {link?.[1]}
          </a>
        ) : (
          <span key={key}>{link?.[1] ?? piece}</span>
        ),
      );
    } else {
      nodes.push(
        <em key={key} className="italic">
          {piece.slice(1, -1)}
        </em>,
      );
    }
    last = match.index + piece.length;
  }

  if (last < text.length) nodes.push(text.slice(last));
  return nodes;
}

const headingSize = ["text-base", "text-sm", "text-sm", "text-sm", "text-sm", "text-sm"];

/**
 * AssistantMarkdown shows an answer with the shapes a model writes: lists,
 * tables, code and emphasis. It builds React elements, so no HTML from the
 * provider is ever inserted into the window.
 */
export function AssistantMarkdown({ text }: { text: string }) {
  const blocks = blocksOf(text);

  return (
    <div className="space-y-2 break-words [overflow-wrap:anywhere]">
      {blocks.map((block, index) => {
        const key = `block-${index}`;
        switch (block.kind) {
          case "heading": {
            const Tag = `h${Math.min(block.level + 2, 6)}` as "h3" | "h4" | "h5" | "h6";
            return (
              <Tag key={key} className={`font-semibold ${headingSize[block.level - 1]}`}>
                {inline(block.text, key)}
              </Tag>
            );
          }
          case "list": {
            const Tag = block.ordered ? "ol" : "ul";
            return (
              <Tag
                key={key}
                className={`space-y-1 pl-4 ${block.ordered ? "list-decimal" : "list-disc"}`}
              >
                {block.items.map((item, itemIndex) => (
                  <li key={`${key}-${itemIndex}`}>{inline(item, `${key}-${itemIndex}`)}</li>
                ))}
              </Tag>
            );
          }
          case "table":
            return (
              <div key={key} className="overflow-x-auto rounded-md border border-border">
                <table className="w-full border-collapse text-xs">
                  <thead className="bg-muted/50">
                    <tr>
                      {block.head.map((cell, cellIndex) => (
                        <th
                          key={`${key}-h-${cellIndex}`}
                          className="border-b border-border px-2 py-1 text-left font-semibold break-words [overflow-wrap:anywhere]"
                        >
                          {inline(cell, `${key}-h-${cellIndex}`)}
                        </th>
                      ))}
                    </tr>
                  </thead>
                  <tbody>
                    {block.rows.map((row, rowIndex) => (
                      <tr key={`${key}-r-${rowIndex}`}>
                        {row.map((cell, cellIndex) => (
                          <td
                            key={`${key}-r-${rowIndex}-${cellIndex}`}
                            className="border-b border-border px-2 py-1 align-top break-words [overflow-wrap:anywhere] last:border-r-0"
                          >
                            {inline(cell, `${key}-r-${rowIndex}-${cellIndex}`)}
                          </td>
                        ))}
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            );
          case "code":
            return (
              <pre
                key={key}
                className="overflow-x-auto rounded-md bg-muted px-2 py-1.5 font-mono text-xs"
              >
                <code>{block.text}</code>
              </pre>
            );
          case "quote":
            return (
              <blockquote
                key={key}
                className="border-l-2 border-border pl-2 text-muted-foreground"
              >
                {inline(block.lines.join(" "), key)}
              </blockquote>
            );
          case "rule":
            return <hr key={key} className="border-border" />;
          default:
            return (
              <Fragment key={key}>
                <p>{inline(block.text, key)}</p>
              </Fragment>
            );
        }
      })}
    </div>
  );
}

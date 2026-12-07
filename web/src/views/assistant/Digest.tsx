// One look for the chat's digests (the card audit's S16, the owner's 2026-12-07 decision): the main conversation's Today
// card (the hub's `today`) and a routine's brief (`brief`) keep their own data and draw the same parts. A head with the
// card's time by the one time rule, sections headed by one line ("Needs you · 2"; an empty one is that line alone), and
// the record list's compact rows (D11): mark, what it is, one line under it, its time, and › when the whole row opens
// something. Only an action that is not "open" (prepare a meeting, look through chats, mark handled) keeps a button.
import type { ReactNode } from "react";
import { cx } from "../../ui/atoms";
import { Icon, type IconName } from "../../ui/icons";
import { When } from "../../ui/When";

/** The card's head: the sun, its title and, where it has one, when it was written. */
export function DigestHead({ title, at }: { title: string; at?: string }) {
  return (
    <div className="mb-1 flex items-center gap-1.5 text-label font-medium text-ink-2" data-digest-head>
      <Icon name="sun" size={13} />
      <span className="min-w-0 truncate">{title}</span>
      {at && <When at={at} className="ml-auto shrink-0 font-normal text-ink-3" />}
    </div>
  );
}

/**
 * A section: one line naming it and how many it holds, then its rows. With nothing in it the line alone stays (quiet),
 * so a brief keeps the Lark card's fixed sections without a block saying "Nothing".
 */
export function DigestSection({ title, count, empty: none = false, children, testId }: { title: string; count?: number | string; /** Nothing in it, whatever its title says. */ empty?: boolean; children?: ReactNode; testId?: string }) {
  const empty = none || count === 0;
  return (
    <section className="flex flex-col pt-2" data-brief-section data-digest-section={testId}>
      <div role="heading" aria-level={3} className={cx("flex min-h-7 items-center gap-1.5 text-label", empty ? "text-ink-3" : "font-semibold text-ink-2")}>
        {title}
        {count !== undefined && <span className="font-normal text-ink-3">· {count}</span>}
      </div>
      {!empty && <div className="flex flex-col">{children}</div>}
    </section>
  );
}

/** What a row's mark is: an icon in a tone, or the state dot every task list uses. */
export type DigestMark = { icon: IconName; tone: string } | { dot: string };

/**
 * One row, 44 px: its mark, what it is, a line under it, its time or a quiet word, and › when the whole row opens
 * something (`open`). An `action` that is not opening (Prepare, Look through, Mark handled) is a button of its own beside
 * the row, never inside it.
 */
export function DigestRow({ mark, title, detail, at, aside, open, openTitle, action, testId }: {
  mark: DigestMark; title: ReactNode; detail?: ReactNode; at?: string; aside?: ReactNode;
  open?: () => void; openTitle?: string; action?: ReactNode; testId?: string;
}) {
  const body = (
    <>
      <span className="flex w-4 shrink-0 justify-center" aria-hidden>
        {"dot" in mark ? <span className={cx("size-2 rounded-full", mark.dot)} /> : <Icon name={mark.icon} size={13} stroke={2.2} className={mark.tone} />}
      </span>
      <span className="flex min-w-0 flex-1 flex-col">
        <span className="text-meta font-medium [overflow-wrap:anywhere]">{title}</span>
        {detail && <span className="text-label whitespace-pre-line text-ink-2 [overflow-wrap:anywhere]">{detail}</span>}
      </span>
      {at && <When at={at} className="shrink-0 text-label text-ink-3" />}
      {aside}
      {open && <Icon name="chevronRight" size={13} className="shrink-0 text-ink-3" />}
    </>
  );
  return (
    <div className="flex min-w-0 items-center gap-2 border-t border-line first:border-t-0" data-brief-row={testId} data-digest-row={testId}>
      {open
        ? <button type="button" onClick={open} title={openTitle} className="flex min-h-11 min-w-0 flex-1 items-center gap-2.5 py-1.5 text-left hover:bg-hover">{body}</button>
        : <div className="flex min-h-11 min-w-0 flex-1 items-center gap-2.5 py-1.5">{body}</div>}
      {action}
    </div>
  );
}

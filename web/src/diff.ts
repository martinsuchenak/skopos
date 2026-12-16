// A line diff of two texts, for showing what a change does (the apply
// dialog: the settings now against the settings after). Lines are compared
// whole; unchanged stretches longer than twice the context are folded.

export type DiffRow = {
  kind: 'same' | 'del' | 'add' | 'fold';
  a: number; // line number in the old text (0 = none)
  b: number; // line number in the new text (0 = none)
  text: string;
  n?: number; // fold: how many unchanged lines it stands for
};

// Above this many cells the LCS table is not built: the texts are shown as
// all removed and all added, which is still correct, only coarser.
const MAX_CELLS = 4_000_000;

function lines(s: string): string[] {
  if (s === '') return [];
  return s.replace(/\n$/, '').split('\n');
}

// diffLines returns every line of both texts in order, each marked as kept,
// removed (del) or added.
export function diffLines(oldText: string, newText: string): DiffRow[] {
  const a = lines(oldText);
  const b = lines(newText);
  // The common head and tail need no table.
  let head = 0;
  while (head < a.length && head < b.length && a[head] === b[head]) head++;
  let tail = 0;
  while (tail < a.length - head && tail < b.length - head && a[a.length - 1 - tail] === b[b.length - 1 - tail]) tail++;
  const am = a.slice(head, a.length - tail);
  const bm = b.slice(head, b.length - tail);
  const rows: DiffRow[] = [];
  for (let i = 0; i < head; i++) rows.push({ kind: 'same', a: i + 1, b: i + 1, text: a[i] });
  const n = am.length;
  const m = bm.length;
  if (n * m > MAX_CELLS) {
    am.forEach((t, i) => rows.push({ kind: 'del', a: head + i + 1, b: 0, text: t }));
    bm.forEach((t, j) => rows.push({ kind: 'add', a: 0, b: head + j + 1, text: t }));
  } else {
    // lcs[i][j]: the longest common run of am[i:] and bm[j:].
    const lcs: Uint32Array[] = [];
    for (let i = 0; i <= n; i++) lcs.push(new Uint32Array(m + 1));
    for (let i = n - 1; i >= 0; i--) {
      for (let j = m - 1; j >= 0; j--) {
        lcs[i][j] = am[i] === bm[j] ? lcs[i + 1][j + 1] + 1 : Math.max(lcs[i + 1][j], lcs[i][j + 1]);
      }
    }
    let i = 0;
    let j = 0;
    while (i < n || j < m) {
      if (i < n && j < m && am[i] === bm[j]) {
        rows.push({ kind: 'same', a: head + i + 1, b: head + j + 1, text: am[i] });
        i++;
        j++;
      } else if (j >= m || (i < n && lcs[i + 1][j] >= lcs[i][j + 1])) {
        rows.push({ kind: 'del', a: head + i + 1, b: 0, text: am[i] });
        i++;
      } else {
        rows.push({ kind: 'add', a: 0, b: head + j + 1, text: bm[j] });
        j++;
      }
    }
  }
  for (let k = 0; k < tail; k++) {
    rows.push({ kind: 'same', a: a.length - tail + k + 1, b: b.length - tail + k + 1, text: a[a.length - tail + k] });
  }
  return rows;
}

// foldSame keeps `context` unchanged lines around each change and folds
// the rest of an unchanged stretch into one row. With no change at all,
// nothing is folded.
export function foldSame(rows: DiffRow[], context = 3): DiffRow[] {
  if (!rows.some((r) => r.kind !== 'same')) return rows;
  const out: DiffRow[] = [];
  let i = 0;
  while (i < rows.length) {
    if (rows[i].kind !== 'same') {
      out.push(rows[i]);
      i++;
      continue;
    }
    let j = i;
    while (j < rows.length && rows[j].kind === 'same') j++;
    const keepHead = i === 0 ? 0 : context;
    const keepTail = j === rows.length ? 0 : context;
    if (j - i > keepHead + keepTail + 1) {
      out.push(...rows.slice(i, i + keepHead));
      const first = rows[i + keepHead];
      out.push({ kind: 'fold', a: first.a, b: first.b, text: '', n: j - i - keepHead - keepTail });
      out.push(...rows.slice(j - keepTail, j));
    } else {
      out.push(...rows.slice(i, j));
    }
    i = j;
  }
  return out;
}

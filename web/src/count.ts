/** "1 row", "2 rows": a count with its noun in the right number (regular "-s" plurals only). */
export function count(n: number, noun: string): string {
  return `${n} ${n === 1 ? noun : `${noun}s`}`;
}

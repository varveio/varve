/** count writes a number of things in words: `1 path`, `2,402 paths`. */
export function countOf(value: number, one: string, many = `${one}s`) {
  return `${value.toLocaleString()} ${value === 1 ? one : many}`;
}

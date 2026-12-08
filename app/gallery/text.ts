/* Text for the gallery's samples. */

/** `phrase` repeated and cut to exactly `length` characters, never ending on
 *  a space or inside a code span: text at its limit. */
export function exactly(length: number, phrase: string): string {
  let text = "";
  while (text.length < length) text += `${phrase} `;
  text = text.slice(0, length);
  if (text.endsWith(" ")) text = `${text.slice(0, -1)}x`;
  // A cut through a `code` span leaves it open: close it on the last character
  // (or drop it if it opens there).
  if ((text.match(/`/g) ?? []).length % 2 === 1)
    text = `${text.slice(0, -1)}${text.endsWith("`") ? "x" : "`"}`;
  return text;
}

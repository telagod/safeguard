import { mapOccurrences } from "@/lib/utils";

// Only the marked spans in a translated sentence become elements. Other text
// stays literal, even when a translation contains angle brackets.
export function renderBold(text: string) {
  return mapOccurrences(
    text.split(/<b>(.*?)<\/b>/),
    (part) => part,
    (part, key, index) => (index % 2 === 1 ? <b key={key}>{part}</b> : part),
  );
}

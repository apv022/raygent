// Icon helper shared by modules that build DOM. Icons are decorative (aria-hidden); text carries meaning.
const NS = 'http://www.w3.org/2000/svg';

/** Sprite location: <html data-ui-icons="/static/ui/icons/sprite.svg">, or next to this module. */
export function spriteUrl(doc = document) {
  return doc.documentElement.dataset.uiIcons || new URL('../icons/sprite.svg', import.meta.url).href;
}

export function icon(name, doc = document) {
  const svg = doc.createElementNS(NS, 'svg');
  svg.setAttribute('class', 'ui-icon');
  svg.setAttribute('aria-hidden', 'true');
  svg.setAttribute('focusable', 'false');
  const use = doc.createElementNS(NS, 'use');
  use.setAttribute('href', `${spriteUrl(doc)}#${name}`);
  svg.append(use);
  return svg;
}

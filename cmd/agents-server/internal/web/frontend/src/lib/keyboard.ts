export const shortcutModifier = /Mac|iPhone|iPad/.test(navigator.platform) ? '⌘' : 'Ctrl';

// Safari can report the key that confirms an IME candidate after compositionend.
export function isComposing(event: KeyboardEvent) {
  return event.isComposing || event.keyCode === 229;
}

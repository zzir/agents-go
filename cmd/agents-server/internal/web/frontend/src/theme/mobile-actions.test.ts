// @vitest-environment jsdom
import { afterEach, beforeEach, expect, it } from 'vitest';
import css from './mobile-actions.css?raw';

// jsdom has no viewport layout or pseudo-element styles. Apply the phone
// rules with a child standing in for the transparent target.
let sheet: HTMLStyleElement;
beforeEach(() => {
  sheet = document.createElement('style');
  sheet.textContent = css;
  document.head.append(sheet);
  const rules = sheet.sheet!.cssRules;
  expect(rules).toHaveLength(1);
  const phone = rules[0] as CSSMediaRule;
  expect(phone.conditionText).toBe('(max-width: 767px)');
  sheet.textContent = Array.from(phone.cssRules, rule => rule.cssText).join('\n')
    .replace(/::(?:after|before)/g, ' > .target');
});
afterEach(() => {
  sheet.remove();
  document.body.replaceChildren();
});

function action(component: string) {
  return `<button data-size="small" data-variant="default" data-component="${component}"><span class="target"></span></button>`;
}
const style = (selector: string) => getComputedStyle(document.querySelector(selector)!);

it.each(['side-panel', 'hub-view', 'mobile-actions'])('reserves the full target for %s actions', scope => {
  document.body.innerHTML = `<div class="${scope}">${action('Button')}${action('IconButton')}</div>`;
  const text = style('button:first-child');
  expect(text.height).toBe('32px');
  expect(text.marginBlock).toBe('6px');
  const icon = style('button:last-child');
  expect([icon.width, icon.minWidth, icon.height, icon.marginInline]).toEqual(['32px', '32px', '32px', '6px']);
  for (const target of document.querySelectorAll('.target')) {
    const area = getComputedStyle(target);
    expect([area.position, area.minWidth, area.height]).toEqual(['absolute', '44px', '44px']);
  }
});

it.each(['side-panel', 'process-timeline mobile-actions'])('extends the split menu away from Reject in %s', scope => {
  document.body.innerHTML = `<div class="${scope}">
    <div data-component="ButtonGroup"><div>${action('Button')}</div><div>${action('IconButton')}</div></div>
  </div>`;
  expect(style('[data-component="ButtonGroup"] > div').marginInlineEnd).toBe('0px');
  expect(style('div:last-child > button').marginInline).toBe('0 12px');
  expect(style('div:last-child > button > .target').left).toBe('calc(50% + 6px)');
});

it('keeps Stop at the far edge of the task row', () => {
  document.body.innerHTML = `<div class="side-panel">
    <button data-size="small" data-variant="invisible" data-component="IconButton" class="task-row-stop"></button>
  </div>`;
  expect(style('.task-row-stop').marginInlineStart).toBe('auto');
});

it('leaves full rows, switches and unrelated dialogs alone', () => {
  document.body.innerHTML = `<div class="side-panel">
    <button class="task-row-open"></button><button role="switch" data-size="small"></button>
  </div><div class="settings-panel">${action('Button')}</div>`;
  for (const button of document.querySelectorAll('button')) expect(getComputedStyle(button).height).not.toBe('32px');
});

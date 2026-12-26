import { describe, expect, it } from 'vitest';
import { TERMINAL_FONT_FAMILY } from './terminal-font';

describe('TERMINAL_FONT_FAMILY', () => {
  it('puts monospace fonts before proportional CJK fallbacks', () => {
    const fonts = TERMINAL_FONT_FAMILY.split(',').map((f) => f.trim());
    const menlo = fonts.indexOf('Menlo');
    const monaco = fonts.indexOf('Monaco');
    const consolas = fonts.indexOf('Consolas');
    const pingFang = fonts.indexOf('"PingFang SC"');
    const yaHei = fonts.indexOf('"Microsoft YaHei UI"');

    expect(menlo).toBeGreaterThanOrEqual(0);
    expect(monaco).toBeGreaterThanOrEqual(0);
    expect(consolas).toBeGreaterThanOrEqual(0);
    expect(pingFang).toBeGreaterThan(menlo);
    expect(pingFang).toBeGreaterThan(monaco);
    expect(pingFang).toBeGreaterThan(consolas);
    expect(yaHei).toBeGreaterThan(menlo);
    expect(fonts[fonts.length - 1]).toBe('monospace');
  });
});

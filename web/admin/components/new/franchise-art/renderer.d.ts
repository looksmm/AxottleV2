export const themes: Record<string, { name: string; color: string }>;
export const scenes: [string, string][];
export function canvas(w: number, h: number): HTMLCanvasElement;
export function landscape(
  theme: (typeof themes)[string],
  variation: number,
): HTMLCanvasElement;
export function renderAsset(
  el: HTMLCanvasElement,
  key: string,
  state: { color: string; letter: string },
  background: HTMLCanvasElement,
  custom?: HTMLCanvasElement | null,
): void;
export function blobOf(el: HTMLCanvasElement, type?: string): Promise<Blob>;
export function icoFile(el: HTMLCanvasElement): Promise<Blob>;
export function save(name: string, data: Blob): void;
export function zip(entries: [string, Blob][]): Promise<Blob>;
export function readLogo(src: string): Promise<HTMLCanvasElement>;
export function asData(file: File): Promise<string>;

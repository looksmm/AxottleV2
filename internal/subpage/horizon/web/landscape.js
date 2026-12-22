// Bundled in the same module as the panel's franchise-art renderer.
const { theme, variation, accent } = document.body.dataset;
const palette = Object.hasOwn(themes, theme) ? themes[theme] : themes.horizon;
const variant = /^\d{1,4}$/.test(variation) ? Number(variation) : 0;
const root = document.documentElement.style;
root.setProperty('--scene-sky', palette.sky[0]);
root.setProperty('--scene-bg', palette.light);

// A custom accent belongs to controls. The landscape has its own palette.
if (document.querySelector('.panorama')) {
  const color = /^#[0-9a-f]{6}$/i.test(accent) ? accent : palette.color;
  document.body.style.setProperty('--blue', color);
}
const scene = landscape(palette, variant);
scene.id = 'sky';
scene.setAttribute('aria-hidden', 'true');
document.getElementById('sky').replaceWith(scene);

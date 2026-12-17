// Pick the theme before anything paints, so dark mode never flashes white.
(function () {
  var t = null;
  try { t = localStorage.getItem('haven-theme'); } catch (e) {}
  if (!t) t = matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light';
  document.documentElement.dataset.theme = t;
})();

/* 在首次繪製前套用已存的外觀偏好，避免 TUI 主題與左下停靠閃一下預設樣式 */
(function () {
  try {
    var o = JSON.parse(localStorage.getItem('sideeye.custom.v1') || '{}');
    var d = document.documentElement;
    if (o.skin === 'tui') d.dataset.theme = 'tui';
    if (o.dock === 'left') d.dataset.dock = 'left';
    if (o.scale === 'compact' || o.scale === 'large') d.dataset.petSize = o.scale;
  } catch (e) { /* 無法讀取就用預設 */ }
})();

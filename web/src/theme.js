// Runs before anything is drawn, so a chosen theme never flashes the wrong way.
try { const t = localStorage.getItem('theme'); if (t) document.documentElement.dataset.theme = t; } catch { /* storage is blocked */ }

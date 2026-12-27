// Finance Tracker - multi-category evolution chart tooltip.
//
// Positions the guide line, per-series dots, and tooltip card using ONLY the
// integer canvas coordinates and pre-formatted strings embedded by the server
// in <script type="application/json" class="cat-chart-data">. Zero financial
// math or formatting happens here.
//
// Listeners are delegated to document so htmx swaps of #category-history work
// immediately without re-initialisation.

(function () {
  'use strict';

  const CANVAS_WIDTH = 1000;
  const CANVAS_HEIGHT = 240;
  function isEN() {
    return (document.documentElement.lang || '').toLowerCase().startsWith('en');
  }
  function gapMessage() {
    return isEN() ? 'No rate' : 'Sin tasa';
  }
  function isPeakTag(tag) {
    return tag === 'PICO' || tag === 'PEAK';
  }

  const cache = new WeakMap();
  const current = new WeakMap();

  function parts(plot) {
    const data = plot.querySelector('.cat-chart-data');
    if (!data) return null;
    let days = cache.get(data);
    if (!days) {
      try {
        days = JSON.parse(data.textContent) || [];
      } catch (err) {
        console.error('category chart: unreadable tooltip data', err);
        days = [];
      }
      cache.set(data, days);
    }
    return {
      days: days,
      guide: plot.querySelector('.cat-chart-guide'),
      dots: plot.querySelector('.cat-chart-dots'),
      tooltip: plot.querySelector('.cat-chart-tooltip'),
      dateEl: plot.querySelector('.cat-tooltip-date'),
      rowsEl: plot.querySelector('.cat-tooltip-rows'),
    };
  }

  function nearest(days, x) {
    let lo = 0;
    let hi = days.length - 1;
    while (lo < hi) {
      const mid = (lo + hi) >> 1;
      if (days[mid].x < x) lo = mid + 1;
      else hi = mid;
    }
    if (lo > 0 && x - days[lo - 1].x <= days[lo].x - x) return lo - 1;
    return lo;
  }

  function show(plot, index) {
    const p = parts(plot);
    if (!p || p.days.length === 0 || !p.tooltip) return;
    index = Math.max(0, Math.min(p.days.length - 1, index));
    current.set(plot, index);
    const day = p.days[index];

    const width = plot.clientWidth;
    const height = plot.clientHeight;
    const left = (day.x / CANVAS_WIDTH) * width;

    p.guide.style.left = left + 'px';
    p.guide.hidden = false;

    p.dateEl.textContent = day.d;

    p.rowsEl.textContent = '';
    p.dots.textContent = '';
    const items = day.items || [];
    let anchorY = height / 2;
    let foundY = false;

    for (let i = 0; i < items.length; i++) {
      const item = items[i];
      const row = document.createElement('div');
      row.className = 'cat-tooltip-row';

      const swatch = document.createElement('span');
      swatch.className = 'cat-swatch cat-swatch-' + item.c;
      row.appendChild(swatch);

      const name = document.createElement('span');
      name.className = 'cat-tooltip-name';
      name.textContent = item.n;
      row.appendChild(name);

      if (item.tag) {
        const tag = document.createElement('span');
        tag.className = 'cat-tooltip-tag is-' + (isPeakTag(item.tag) ? 'peak' : 'drop');
        tag.textContent = item.tag;
        row.appendChild(tag);
      }

      const val = document.createElement('strong');
      val.className = 'cat-tooltip-val';
      val.textContent = item.ok ? item.v : gapMessage();
      row.appendChild(val);

      p.rowsEl.appendChild(row);

      if (item.ok) {
        const dotY = (item.y / CANVAS_HEIGHT) * height;
        if (!foundY || dotY < anchorY) {
          anchorY = dotY;
          foundY = true;
        }
        const dot = document.createElement('span');
        dot.className = 'cat-chart-hover-dot cat-swatch-' + item.c;
        dot.style.left = left + 'px';
        dot.style.top = dotY + 'px';
        p.dots.appendChild(dot);
      }
    }

    p.dots.hidden = !foundY;
    p.tooltip.hidden = false;

    const tw = p.tooltip.offsetWidth;
    const th = p.tooltip.offsetHeight;
    const gap = 12;
    let tx = left + gap;
    if (tx + tw > width) tx = left - gap - tw;
    tx = Math.max(0, Math.min(width - tw, tx));
    let ty = anchorY - th - gap;
    if (ty < 0) ty = Math.min(height - th, anchorY + gap);
    ty = Math.max(0, Math.min(height - th, ty));
    p.tooltip.style.transform = 'translate(' + Math.round(tx) + 'px, ' + Math.round(ty) + 'px)';
  }

  function hide(plot) {
    const p = parts(plot);
    if (!p) return;
    p.guide.hidden = true;
    p.dots.hidden = true;
    p.tooltip.hidden = true;
    current.delete(plot);
  }

  function showAtPointer(plot, event) {
    const p = parts(plot);
    if (!p || p.days.length === 0) return;
    const rect = plot.getBoundingClientRect();
    if (rect.width === 0) return;
    const x = ((event.clientX - rect.left) / rect.width) * CANVAS_WIDTH;
    show(plot, nearest(p.days, x));
  }

  document.addEventListener('pointermove', function (event) {
    const plot = event.target.closest && event.target.closest('.cat-chart-plot');
    if (plot) showAtPointer(plot, event);
  });

  document.addEventListener('pointerdown', function (event) {
    const plot = event.target.closest && event.target.closest('.cat-chart-plot');
    if (plot) {
      showAtPointer(plot, event);
      return;
    }
    document.querySelectorAll('.cat-chart-plot').forEach(hide);
  });

  document.addEventListener('pointerleave', function (event) {
    if (event.pointerType === 'touch') return;
    const target = event.target;
    if (target instanceof Element && target.classList.contains('cat-chart-plot')) hide(target);
  }, true);

  document.addEventListener('focusin', function (event) {
    const target = event.target;
    if (target instanceof Element && target.classList.contains('cat-chart-plot')) {
      const p = parts(target);
      if (p && p.days.length > 0) show(target, p.days.length - 1);
    }
  });

  document.addEventListener('focusout', function (event) {
    const target = event.target;
    if (target instanceof Element && target.classList.contains('cat-chart-plot')) hide(target);
  });

  document.addEventListener('keydown', function (event) {
    const plot = event.target;
    if (!(plot instanceof Element) || !plot.classList.contains('cat-chart-plot')) return;
    const p = parts(plot);
    if (!p || p.days.length === 0) return;
    const at = current.has(plot) ? current.get(plot) : p.days.length - 1;
    let next = null;
    switch (event.key) {
      case 'ArrowLeft': next = at - 1; break;
      case 'ArrowRight': next = at + 1; break;
      case 'Home': next = 0; break;
      case 'End': next = p.days.length - 1; break;
      case 'Escape': hide(plot); return;
      default: return;
    }
    event.preventDefault();
    show(plot, next);
  });

  window.addEventListener('resize', function () {
    document.querySelectorAll('.cat-chart-plot').forEach(function (plot) {
      if (current.has(plot)) show(plot, current.get(plot));
    });
  });
})();

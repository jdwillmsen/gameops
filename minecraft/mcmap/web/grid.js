'use strict';

// A small table that sorts, filters and pages rows already in the page,
// for the list of players and the tallies. The caller holds the state, so
// that a table drawn again for fresher figures stays as the reader left it.
(() => {
  const SIZES = [10, 25, 50, 0];

  const el = (tag, className, content) => {
    const node = document.createElement(tag);
    if (className) node.className = className;
    if (content !== undefined) node.textContent = content;
    return node;
  };

  const fold = (s) => String(s).toLocaleLowerCase();
  const compare = (a, b) => (typeof a === 'number' && typeof b === 'number' ? a - b : String(a).localeCompare(String(b)));

  const state = () => ({ sort: null, size: SIZES[0], page: 0, q: '' });

  // columns: { id, label, value(row), cell(row) -> Node or text, numeric }.
  // share(row), where given, is how much of the row's width to shade, 0 to 1.
  // key names the controls, so that the caller can give focus back to one.
  function make({ key, label, columns, st, filter, share }) {
    const node = el('div', 'data-grid');
    const scroll = el('div', 'data-scroll');
    const table = el('table');
    table.setAttribute('aria-label', label);
    const head = el('thead');
    const heading = el('tr');
    const body = el('tbody');
    const pager = el('div', 'data-pager');
    const said = el('span', 'data-said');
    let rows = [];

    let search = null;
    if (filter) {
      search = el('input', 'data-filter');
      search.type = 'search';
      search.value = st.q;
      search.placeholder = filter;
      search.setAttribute('aria-label', filter);
      search.dataset.pos = `grid:${key}:filter`;
      search.addEventListener('input', () => { st.q = search.value; st.page = 0; draw(); });
      node.append(search);
    }

    const heads = columns.map((col) => {
      const th = el('th', col.numeric ? 'numeric' : '');
      th.setAttribute('scope', 'col');
      const by = el('button', 'data-sort', col.label);
      by.type = 'button';
      by.dataset.pos = `grid:${key}:sort:${col.id}`;
      // Figures are wanted biggest first and words from the start; a third
      // press goes back to the order the rows came in.
      const first = col.numeric ? -1 : 1;
      by.addEventListener('click', () => {
        if (!st.sort || st.sort.id !== col.id) st.sort = { id: col.id, dir: first };
        else if (st.sort.dir === first) st.sort = { id: col.id, dir: -first };
        else st.sort = null;
        st.page = 0;
        draw();
      });
      th.append(by);
      heading.append(th);
      return th;
    });
    head.append(heading);
    table.append(head, body);
    scroll.append(table);

    const sizes = el('select', 'data-size');
    sizes.setAttribute('aria-label', `Rows a page of ${label}`);
    sizes.dataset.pos = `grid:${key}:size`;
    for (const n of SIZES) {
      const option = el('option', '', n === 0 ? 'All' : `${n} rows`);
      option.value = String(n);
      sizes.append(option);
    }
    sizes.value = String(st.size);
    sizes.addEventListener('change', () => { st.size = Number(sizes.value); st.page = 0; draw(); });
    const turn = (by, words, name) => {
      const b = el('button', 'mini', words);
      b.type = 'button';
      b.dataset.pos = `grid:${key}:${name}`;
      b.setAttribute('aria-label', `${name === 'prev' ? 'Previous' : 'Next'} page of ${label}`);
      b.addEventListener('click', () => {
        st.page += by;
        draw();
        // A disabled button loses focus to the page; the way back keeps it.
        if (b.disabled) (by > 0 ? prev : next).focus();
      });
      return b;
    };
    const prev = turn(-1, '‹', 'prev');
    const next = turn(1, '›', 'next');
    pager.append(sizes, prev, said, next);
    node.append(scroll, pager);

    function draw() {
      const q = fold(st.q.trim());
      const matching = !filter || q === '' ? rows.slice() : rows.filter((row) => columns.some((c) => !c.numeric && fold(c.value(row)).includes(q)));
      const by = st.sort && columns.find((c) => c.id === st.sort.id);
      if (by) matching.sort((a, b) => st.sort.dir * compare(by.value(a), by.value(b)));
      const size = st.size || Math.max(1, matching.length);
      const pages = Math.max(1, Math.ceil(matching.length / size));
      st.page = Math.min(pages - 1, Math.max(0, st.page));
      body.replaceChildren(...matching.slice(st.page * size, (st.page + 1) * size).map((row) => {
        const tr = el('tr');
        // A bar behind the row, for the eye only: the figure is in the row.
        if (share) {
          tr.classList.add('ranked');
          tr.style.setProperty('--share', `${(share(row) * 100).toFixed(1)}%`);
        }
        for (const col of columns) {
          const td = el('td', col.numeric ? 'numeric' : '');
          const content = col.cell ? col.cell(row) : col.value(row);
          if (content instanceof Node) td.append(content); else td.textContent = String(content);
          tr.append(td);
        }
        return tr;
      }));
      columns.forEach((col, i) => {
        const dir = by && by.id === col.id ? (st.sort.dir > 0 ? 'ascending' : 'descending') : 'none';
        heads[i].setAttribute('aria-sort', dir);
      });
      // A table that fits on the smallest page has nothing to page.
      pager.hidden = rows.length <= SIZES[0];
      if (search) search.hidden = rows.length <= SIZES[0] && st.q === '';
      said.textContent = matching.length === 0 ? 'Nothing matches' : `${st.page + 1} of ${pages}`;
      prev.disabled = st.page === 0;
      next.disabled = st.page >= pages - 1;
    }

    function update(fresh) {
      rows = fresh;
      draw();
      return node;
    }

    return { node, update };
  }

  window.mcgrid = { make, state };
})();

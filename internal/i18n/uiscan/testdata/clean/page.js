'use strict';
/* The renderer: prose comes from the view model, never from here. */
const EVENT = 'view';
function render(vm) {
  const el = document.getElementById('page');
  el.classList.add('page', `page-${vm.id}`);
  el.dataset.step = String(vm.step);
  return el;
}

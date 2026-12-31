<template>
  <svg aria-hidden="true" width="1em" height="1em" viewBox="0 0 24 24" fill="none"
    stroke="currentColor" stroke-width="1.75" stroke-linejoin="round" stroke-linecap="round">
    <path :d="paths[name]" />
  </svg>
</template>

<script setup>
defineProps({ name: { type: String, required: true } })
const paths = {
  layers: 'M12 3 2 8l10 5 10-5-10-5ZM2 12l10 5 10-5M2 16l10 5 10-5',
  box: 'm12 2 9 5v10l-9 5-9-5V7l9-5Zm0 20V12L3 7m9 5 9-5M7.5 4.5l9 5',
  search: 'M17 10a7 7 0 1 1-14 0 7 7 0 0 1 14 0Zm-2 5 6 6',
  list: 'M8 5h13M8 12h13M8 19h13M3 5h.5M3 12h.5M3 19h.5',
  compare: 'M3 4h18v16H3zM3 9h18M9 4v16M15 4v16',
  drive: 'M6 4h12l4 10v6H2v-6L6 4ZM2 14h20M6 17h1M10 17h1',
  server: 'M3 4h18v6H3zM3 14h18v6H3zM6 7h1m-1 10h1'
}
</script>

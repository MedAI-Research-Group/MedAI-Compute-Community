export function chartColors(dark) {
  return dark
    ? {
        label: '#94a3b8', text: '#f8fafc', surface: '#080d20', grid: 'rgba(255, 255, 255, 0.12)',
        series: ['#93c5fd', '#5eead4', '#fcd34d', '#c4b5fd', '#cbd5e1']
      }
    : {
        label: '#62748e', text: '#020617', surface: '#fff', grid: '#e2e8f0',
        series: ['#2563eb', '#0f766e', '#b45309', '#7c3aed', '#64748b']
      }
}

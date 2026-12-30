// Both libraries list ready versions newest first. Keep the displayed version
// and the mount target together, including for in-place dataset references.
export function resourceCards(kind, data, visibility) {
  const dataset = kind === 'datasets'
  const items = dataset ? data?.datasets : data
  return (items || []).filter(item => item.versions?.length).map(item => {
    const latest = item.versions[0]
    const target = dataset ? latest.reference : latest.id
    const parameter = dataset ? 'datasetReference' : 'modelVersionId'
    return {
      key: [kind, visibility || item.visibility, item.id].join(':'),
      name: item.name,
      resourceId: String(item.id),
      versionId: latest.id,
      readyAt: Date.parse(latest.readyAt) || 0,
      nextVersion: dataset ? 'v' + ((item.lastNumber || latest.number) + 1)
        : /^v?\d+$/.test(latest.version) ? 'v' + (Number(latest.version.replace(/^v/, '')) + 1) : '',
      description: item.description,
      kind,
      label: dataset ? '数据集' : '模型权重',
      visibility: visibility || item.visibility,
      version: dataset ? 'v' + latest.number : latest.version,
      size: latest.size,
      files: dataset ? latest.fileCount : latest.files?.length || 0,
      mounts: (dataset ? latest.mounts : latest.instances)?.length || 0,
      details: { name: kind, query: { versionId: latest.id } },
      mount: target && { name: 'instance', query: { create: '1', [parameter]: target } }
    }
  })
}

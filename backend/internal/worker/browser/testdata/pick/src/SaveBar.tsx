import { useState } from 'react'

export function SaveBar({ onSave }) {
  const [busy] = useState(false)
  return (
    <div className="bar">
      <span>{busy ? 'Saving' : 'Ready'}</span>
      <button type="submit" onClick={onSave}>
        Save
      </button>
    </div>
  )
}

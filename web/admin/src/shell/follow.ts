export function follow(key: unknown) {
  return (group: HTMLElement) => {
    void key
    const marker = group.querySelector<HTMLElement>(':scope > .marker')
    const place = () => {
      const active = group.querySelector<HTMLElement>('[aria-current="page"], [aria-pressed="true"]')
      if (!marker) return
      marker.hidden = !active || active.offsetWidth === 0
      if (!active) return
      const box = group.getBoundingClientRect()
      const at = active.getBoundingClientRect()
      marker.style.transform = `translate(${at.left - box.left + group.scrollLeft}px, ${at.top - box.top + group.scrollTop}px)`
      marker.style.width = `${at.width}px`
      marker.style.height = `${at.height}px`
    }
    place()
    const frame = requestAnimationFrame(() => requestAnimationFrame(() => marker?.classList.add('moving')))
    const resize = new ResizeObserver(place)
    resize.observe(group)
    return () => { cancelAnimationFrame(frame); resize.disconnect() }
  }
}

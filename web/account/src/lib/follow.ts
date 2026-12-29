export function follow(key: unknown) {
  return (group: HTMLElement) => {
    void key
    const marker = group.querySelector<HTMLElement>(':scope > .marker')
    const place = () => {
      const active = group.querySelector<HTMLElement>('[aria-current="page"]')
      if (!marker) return
      marker.classList.toggle('moving', !marker.hidden)
      marker.hidden = !active || active.offsetWidth === 0
      if (!active) return
      marker.style.transform = `translate(${active.offsetLeft}px, ${active.offsetTop}px)`
      marker.style.width = `${active.offsetWidth}px`
      marker.style.height = `${active.offsetHeight}px`
    }
    place()
    const resize = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(place)
    resize?.observe(group)
    return () => resize?.disconnect()
  }
}

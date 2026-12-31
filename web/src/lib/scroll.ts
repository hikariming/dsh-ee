/** 外壳里滚动的是内容区那张「纸」，不是窗口；外壳之外的页面（落地页、登录）仍是窗口滚动。 */
export function appScroller(): Element | null {
  return document.querySelector("[data-app-scroll]") ?? document.scrollingElement;
}

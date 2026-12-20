import React, {useState} from 'react'
import Markdown from 'react-markdown'
import gfm from 'remark-gfm'

class NotesBoundary extends React.Component<{source:string;children:React.ReactNode}> {
  state = {failed:false}
  static getDerivedStateFromError(){ return {failed:true} }
  render(){return this.state.failed ? <div className="whitespace-pre-wrap">{this.props.source}</div> : this.props.children}
}

export default function ReleaseNotes({source}:{source:string}) {
  const [expanded,setExpanded] = useState(false)
  return <div className="min-w-0">
    <div className={`select-text overflow-y-auto rounded-xl bg-black/[.04] dark:bg-black/20 p-3.5 text-[13px] leading-6 [overflow-wrap:anywhere] space-y-2.5 [&_h1]:text-base [&_h2]:text-base [&_h3]:text-sm [&_:is(h1,h2,h3,h4,h5,h6,strong)]:font-semibold [&_li]:my-1 [&_ul]:list-disc [&_ol]:list-decimal [&_:is(ul,ol)]:pl-5 [&_blockquote]:border-l-2 [&_blockquote]:border-blue-400 [&_blockquote]:pl-3 [&_blockquote]:text-[var(--text-secondary)] [&_code]:bg-black/5 [&_code]:rounded [&_code]:px-1 [&_pre]:overflow-x-auto [&_pre]:p-2 [&_pre]:bg-black/5 [&_a]:text-blue-500 [&_a]:underline [&_:is(th,td)]:border [&_:is(th,td)]:border-[var(--border-hairline)] [&_:is(th,td)]:p-2 ${expanded?'':'max-h-60'}`}>
      <NotesBoundary source={source}>
        <Markdown skipHtml remarkPlugins={[gfm]} components={{
          img:({alt})=><>{alt}</>,
          a:({href,children})=>href && /^https:\/\//i.test(href) && URL.canParse(href) ? <a href={href} target="_blank" rel="noopener noreferrer">{children}</a> : <>{children}</>,
          table:({children})=><div className="overflow-x-auto"><table>{children}</table></div>
        }}>{source}</Markdown>
      </NotesBoundary>
    </div>
    {source.length>240 && <button className="text-xs text-blue-500 mt-2" onClick={()=>setExpanded(!expanded)}>{expanded?'收起说明':'展开全部说明'}</button>}
  </div>
}

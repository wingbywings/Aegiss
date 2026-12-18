import ReactMarkdown from "react-markdown";
import gfm from "remark-gfm";

export default function Markdown({ text }: { text: string }) {
  return (
    <article className="mx-auto max-w-4xl text-sm leading-7 [overflow-wrap:anywhere] [&_blockquote]:border-l-4 [&_blockquote]:pl-4 [&_code]:bg-muted [&_h1]:mb-5 [&_h1]:text-2xl [&_h1]:font-semibold [&_h2]:mt-6 [&_h2]:mb-2 [&_h2]:text-lg [&_h2]:font-semibold [&_h3]:mt-4 [&_h3]:font-semibold [&_li]:my-1 [&_ol]:list-decimal [&_ol]:pl-6 [&_p]:my-3 [&_pre]:overflow-auto [&_pre]:bg-muted [&_pre]:p-3 [&_table]:w-full [&_td]:border [&_td]:p-2 [&_th]:border [&_th]:bg-muted [&_th]:p-2 [&_ul]:list-disc [&_ul]:pl-6">
      <ReactMarkdown
        skipHtml
        remarkPlugins={[gfm]}
        components={{
          table: ({ children }) => (
            <div className="my-3 overflow-x-auto">
              <table className="min-w-[38rem]">{children}</table>
            </div>
          ),
          img: ({ alt }) => <span>{alt}</span>,
          a: ({ href, children }) =>
            href && /^https?:\/\//i.test(href) ? (
              <a href={href} target="_blank" rel="noreferrer noopener" className="text-primary underline">
                {children}
              </a>
            ) : (
              <span>{children}</span>
            ),
        }}
      >
        {text}
      </ReactMarkdown>
    </article>
  );
}

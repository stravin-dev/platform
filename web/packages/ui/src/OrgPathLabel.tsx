import { Fragment } from "react";

export interface OrgPathLabelProps {
  path: string;
  className?: string;
}

export function OrgPathLabel({ path, className = "" }: OrgPathLabelProps) {
  const segments = path.split("/").filter(Boolean);
  const wrapperClass = className ? `break-words ${className}` : "break-words";

  if (segments.length <= 1) {
    return (
      <span title={path} className={wrapperClass}>
        {segments[0] ?? path}
      </span>
    );
  }

  const parents = segments.slice(0, -1);
  const leaf = segments[segments.length - 1]!;

  return (
    <span title={path} className={wrapperClass}>
      {parents.map((seg, idx) => (
        <Fragment key={`${idx}-${seg}`}>
          <span className="font-normal text-text-muted">{seg}/</span>
          <wbr />
        </Fragment>
      ))}
      <span className="font-semibold">{leaf}</span>
    </span>
  );
}

// The React Flow half of the benchmark: the same graph and the same motion as
// fluid.go, timed with requestAnimationFrame.
import { Background, Handle, MiniMap, Position, ReactFlow, ReactFlowProvider, useReactFlow } from "@xyflow/react";
import "@xyflow/react/dist/style.css";
import { memo, useEffect } from "react";
import { createRoot } from "react-dom/client";

const graph = await (await fetch("/graph.json")).json();

const Table = memo(({ data }) => (
  <div className="table">
    <header style={{ height: graph.header }}>{data.name}</header>
    {data.columns.map((c) => (
      <div key={c.key} style={{ height: graph.row }}>
        {["L", "R"].map((side) =>
          ["s", "t"].map((role) => (
            <Handle
              key={side + role}
              id={`${side}${role}:${c.key}`}
              type={role === "s" ? "source" : "target"}
              position={side === "L" ? Position.Left : Position.Right}
            />
          )),
        )}
        {c.key}
        <span>{c.type}</span>
      </div>
    ))}
  </div>
));

const nodeTypes = { table: Table };
const nodes = graph.nodes.map((n) => ({
  id: n.id, type: "table", position: { x: n.x, y: n.y }, width: n.width, height: n.height,
  data: { name: n.id, columns: n.columns },
}));

function record(seconds, step) {
  return new Promise((done) => {
    const frames = [];
    let start;
    requestAnimationFrame(function tick(now) {
      start ??= now;
      frames.push(now);
      const t = (now - start) / 1000;
      if (t >= seconds) return done(frames);
      step(t);
      requestAnimationFrame(tick);
    });
  });
}

let started = false; // the effect can run again, and a second script would double the work

function Script() {
  const flow = useReactFlow();
  useEffect(() => {
    if (started) return;
    started = true;
    const run = async () => {
      await new Promise((r) => setTimeout(r, graph.settle * 1000));
      await fetch("/phase?name=start");
      // Work in screen pixels, so that a desktop with larger text does not make
      // this half draw bigger tables, and so fewer of them, than the other.
      const scale = devicePixelRatio;
      const w = innerWidth * scale, h = innerHeight * scale;
      const look = (x, y, zoom) =>
        flow.setViewport({ x: (w / 2 - x * zoom) / scale, y: (h / 2 - y * zoom) / scale, zoom: zoom / scale });
      const pan = await record(graph.seconds, (t) => {
        const zoom = 0.7 + 0.35 * Math.sin(t * 0.9);
        const x = graph.cx + graph.rx * Math.cos(t * 0.7), y = graph.cy + graph.ry * Math.sin(t * 1.1);
        look(x, y, zoom);
      });
      await fetch("/phase?name=pan", { method: "POST", body: JSON.stringify(pan) });
      const home = graph.nodes.find((n) => n.id === graph.hub);
      look(home.x, home.y, 0.7);
      const drag = await record(graph.seconds, (t) => {
        flow.setNodes((all) => all.map((n) => n.id === graph.hub
          ? { ...n, position: { x: home.x + 200 * Math.sin(t * 2), y: home.y + 150 * Math.cos(t * 1.5) } } : n));
      });
      await fetch("/phase?name=drag", { method: "POST", body: JSON.stringify(drag) });
    };
    run();
  }, [flow]);
  return null;
}

createRoot(document.getElementById("root")).render(
  <ReactFlowProvider>
    <ReactFlow defaultNodes={nodes} defaultEdges={graph.edges} nodeTypes={nodeTypes} colorMode="dark" fitView minZoom={0.05}>
      <Background gap={24} />
      <MiniMap />
      <Script />
    </ReactFlow>
  </ReactFlowProvider>,
);

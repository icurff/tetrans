import { Area, AreaChart, ResponsiveContainer, Tooltip } from "recharts";
import { bytes } from "./api";

export default function NetworkChart({ samples }: { samples: { rx: number; tx: number }[] }) {
  return (
    <ResponsiveContainer width="100%" height="100%">
      <AreaChart data={samples}>
        <Tooltip formatter={(value) => `${bytes(Number(value))}/s`} labelFormatter={() => "Tốc độ mạng"} />
        <Area type="monotone" dataKey="rx" name="Tải xuống" stroke="#2ca3d9" fill="#2ca3d9" fillOpacity={0.15} isAnimationActive={false} />
        <Area type="monotone" dataKey="tx" name="Tải lên" stroke="#61bea6" fill="#61bea6" fillOpacity={0.12} isAnimationActive={false} />
      </AreaChart>
    </ResponsiveContainer>
  );
}

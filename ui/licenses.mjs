import { readFile, appendFile } from "node:fs/promises"
for (const name of ["react", "react-dom", "scheduler", "lucide-react"]) {
  const license = await readFile("./node_modules/" + name + "/LICENSE", "utf8")
  await appendFile("../cmd/netenv/web/app.js.LEGAL.txt", "\n" + name + "\n" + license.trimEnd() + "\n")
}

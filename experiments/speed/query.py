"""A fixed amount of work (SQLite VM steps, in millions) of one query of the task, as its test runs it. golden | slow | warm"""
import sqlite3, sys, time
name, steps = sys.argv[1], int(sys.argv[2]) if len(sys.argv) > 2 else 150
sql = open("/app/my-sql-query.sql" if name == "slow" else "/in/golden.sql").read().strip()
con = sqlite3.connect("file:/app/oewn.sqlite?mode=ro", uri=True)
if name == "warm":
    con.execute("PRAGMA temp_store=MEMORY"); con.execute("PRAGMA cache_size=-100000")
n = 0
def step():
    global n
    n += 1
    return n >= steps
con.set_progress_handler(step, 1000000)
t = time.perf_counter()
try: rows = len(con.execute(sql).fetchall())
except sqlite3.OperationalError as e: rows = e
print(f"{name} {time.perf_counter()-t:.2f}s {n}M steps, {rows}")

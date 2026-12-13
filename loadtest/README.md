# Load tests

`locustfile.py` defines the two E2 workloads, `LowContentionUser` and
`HighContentionUser`. Requires Python 3 and Locust:

```bash
pip install -r loadtest/requirements.txt
```

Quick single run:

```bash
RUN_ID=try1 locust -f loadtest/locustfile.py --host http://localhost:8080 \
  --headless -u 50 -r 50 -t 30s HighContentionUser
```

For the full E2 matrix, analysis and charts, see `docs/e2-e4-experiments.md`.

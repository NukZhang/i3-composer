#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
python3 scripts/validate-integrations.py
python3 scripts/migrations.py check
(cd frontend && npm ci && npm run build)
(cd backend && mvn clean package)
python3 scripts/migrations.py check --jar backend/target/@@slug@@-0.1.0.jar

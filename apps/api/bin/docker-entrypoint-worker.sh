#!/bin/bash
set -e

python manage.py wait_for_db
# Wait for migrations
python manage.py wait_for_migrations
# Run the processes
CELERY_LOG_LEVEL=${CELERY_LOG_LEVEL:-info}
CELERY_QUEUES=${CELERY_QUEUES:-default}

CELERY_ARGS=(-A plane worker -l "$CELERY_LOG_LEVEL" -Q "$CELERY_QUEUES")
if [ -n "$CELERY_CONCURRENCY" ]; then
  CELERY_ARGS+=(--concurrency "$CELERY_CONCURRENCY")
fi

exec celery "${CELERY_ARGS[@]}"

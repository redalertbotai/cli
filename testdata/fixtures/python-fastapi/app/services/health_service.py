from app.common.utils import format_status
from app.repositories import health_repo


def check_health() -> dict[str, str]:
    return {"status": format_status("health", health_repo.load_status())}

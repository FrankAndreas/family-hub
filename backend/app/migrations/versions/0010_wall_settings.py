"""The wall's settings (spec 2026-12-02 wall view): one row."""

import sqlalchemy as sa
from alembic import op

revision = "0010"
down_revision = "0009"
branch_labels = None
depends_on = None


def upgrade() -> None:
    op.create_table(
        "wall_settings",
        sa.Column("id", sa.Integer(), nullable=False),
        sa.Column("latitude", sa.Float(), nullable=True),
        sa.Column("longitude", sa.Float(), nullable=True),
        sa.Column("calendar_seconds", sa.Integer(), nullable=False),
        sa.Column("clock_seconds", sa.Integer(), nullable=False),
        sa.Column("photo_seconds", sa.Integer(), nullable=False),
        sa.Column("photos_per_round", sa.Integer(), nullable=False),
        sa.Column("hold_minutes", sa.Integer(), nullable=False),
        sa.Column("night_from", sa.String(5), nullable=True),
        sa.Column("night_to", sa.String(5), nullable=True),
        sa.Column("night_style", sa.String(5), nullable=False),
        sa.Column("theme", sa.String(20), nullable=True),
        sa.PrimaryKeyConstraint("id", name="pk_wall_settings"),
    )


def downgrade() -> None:
    op.drop_table("wall_settings")

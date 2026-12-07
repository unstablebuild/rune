//! Compiled only with the integration feature, so rust-analyzer, which
//! analyzes the default features, does not load this module.

use crate::shapes;

pub fn total_area(figures: &[&dyn shapes::Shape]) -> f64 {
    figures.iter().map(|f| f.area()).sum()
}

pub fn unit() -> shapes::Square {
    shapes::Square { side: 1.0 }
}

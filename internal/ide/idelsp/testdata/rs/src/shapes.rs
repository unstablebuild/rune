/// Shape is implemented by every figure.
pub trait Shape {
    /// area returns the surface of the figure.
    fn area(&self) -> f64;
}

/// Square is a Shape with four equal sides.
pub struct Square {
    pub side: f64,
}

impl Shape for Square {
    fn area(&self) -> f64 {
        self.side * self.side
    }
}
/// describe returns the area of any Shape.
pub fn describe(shape: &dyn Shape) -> f64 {
    shape.area()
}

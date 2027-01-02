// Modified for Raygent. Only the streaming GGUF loader is needed.
use crate::quantized::{QTensor, gguf_file::Content};
use crate::{Backend, Result, Shape, Tensor, WithDTypeF};
use std::io::{Read, Seek};
use std::sync::{Arc, Mutex};

pub trait Reader: Read + Seek + Send + Sync {}
impl<T: Read + Seek + Send + Sync> Reader for T {}

pub struct VB<B: Backend> {
    content: Content,
    reader: Mutex<Box<dyn Reader>>,
    used: Mutex<std::collections::HashSet<String>>,
    device: B,
}

impl<B: Backend> VB<B> {
    pub fn load_gguf_with_key_map(
        mut reader: impl Reader + 'static,
        device: B,
        key_map: impl Fn(&str) -> Option<String>,
    ) -> Result<Self> {
        let content = Content::read(&mut reader)?.apply_key_map(key_map);
        Ok(Self {
            content,
            reader: Mutex::new(Box::new(reader)),
            device,
            used: Mutex::new(Default::default()),
        })
    }

    pub fn device(&self) -> &B {
        &self.device
    }

    fn read(&self, name: &str) -> Result<QTensor> {
        let tensor = self
            .content
            .tensor(&mut *self.reader.lock().unwrap(), name)?;
        self.used.lock().unwrap().insert(name.to_string());
        Ok(tensor)
    }

    pub fn qtensor(&self, name: &str) -> Result<Option<QTensor>> {
        self.read(name).map(Some)
    }

    pub fn tensor<T: WithDTypeF>(
        &self,
        name: &str,
        shape: impl Into<Shape>,
    ) -> Result<Tensor<T, B>> {
        let tensor = self.read(name)?;
        if tensor.shape() != &shape.into() {
            crate::bail!("wrong tensor shape for {name}")
        }
        Tensor::from_vec(tensor.dequantize()?, tensor.shape(), &self.device)?.to()
    }

    pub fn tensor_names(&self) -> Vec<&str> {
        self.content
            .tensor_infos
            .keys()
            .map(String::as_str)
            .collect()
    }

    pub fn root(self) -> Path<B> {
        Path {
            vb: self.into(),
            path: vec![],
        }
    }

    pub fn contains(&self, name: &str) -> bool {
        self.content.tensor_infos.contains_key(name)
    }

    pub fn shape(&self, name: &str) -> Option<&Shape> {
        self.content.tensor_infos.get(name).map(|info| &info.shape)
    }

    pub fn check_all_used(&self) -> Result<()> {
        self.check_all_used_with_ignore(|_| false)
    }

    pub fn check_all_used_with_ignore(&self, ignore_f: impl Fn(&str) -> bool) -> Result<()> {
        let used = self.used.lock().unwrap();
        let mut unused = vec![];
        for tensor_name in self.tensor_names() {
            if !used.contains(tensor_name) && !ignore_f(tensor_name) {
                unused.push(tensor_name);
            }
        }
        if !unused.is_empty() {
            unused.sort();
            crate::bail!("{} unused tensors {unused:?}", unused.len())
        }
        Ok(())
    }
}

#[derive(Clone)]
pub struct Path<B: Backend> {
    path: Vec<String>,
    vb: Arc<VB<B>>,
}

impl<B: Backend> Path<B> {
    pub fn device(&self) -> &B {
        self.vb.device()
    }

    pub fn qtensor(&self, name: &str) -> Result<Option<crate::quantized::QTensor>> {
        let name = self.path(name);
        self.vb.qtensor(&name)
    }

    pub fn tensor<T: WithDTypeF>(
        &self,
        name: &str,
        shape: impl Into<Shape>,
    ) -> Result<Tensor<T, B>> {
        let name = self.path(name);
        self.vb.tensor(&name, shape)
    }

    /// Return a new `VarBuilder` adding `s` to the current prefix. This can be think of as `cd`
    /// into a directory.
    pub fn push_prefix<S: ToString>(&self, s: S) -> Self {
        let mut path = self.path.clone();
        path.push(s.to_string());
        Self {
            vb: self.vb.clone(),
            path,
        }
    }

    /// Short alias for `push_prefix`.
    pub fn pp<S: ToString>(&self, s: S) -> Self {
        self.push_prefix(s)
    }

    /// Returns the prefix of the `VarBuilder`.
    pub fn prefix(&self) -> String {
        self.path.join(".")
    }

    /// Check if a tensor with the given name exists.
    pub fn contains(&self, name: &str) -> bool {
        let name = self.path(name);
        self.vb.contains(&name)
    }

    pub fn shape(&self, name: &str) -> Option<&Shape> {
        let name = self.path(name);
        self.vb.shape(&name)
    }

    fn path(&self, tensor_name: &str) -> String {
        if self.path.is_empty() {
            tensor_name.to_string()
        } else {
            [&self.path.join("."), tensor_name].join(".")
        }
    }

    pub fn check_all_used(&self) -> Result<()> {
        self.vb.check_all_used()
    }

    pub fn check_all_used_with_ignore(&self, ignore_f: impl Fn(&str) -> bool) -> Result<()> {
        self.vb.check_all_used_with_ignore(ignore_f)
    }
}
